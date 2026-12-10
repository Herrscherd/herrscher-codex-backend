package codex

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

const (
	workspaceConfigRelative = codexDirName + "/config.toml"
	workspaceAgentsRelative = "AGENTS.md"
	urlTransport            = "http"
	userNotesHeading        = "\n\n# User\n\n"
	workspaceFileMode       = 0o600
	workspaceDirMode        = 0o700
	workspaceStagingSuffix  = ".staging"
)

var (
	// ErrWorkspaceDirEmpty reports a workspace prepared with no directory to write into.
	ErrWorkspaceDirEmpty = errors.New("workspace directory is empty")
	// ErrWorkspaceServer reports an MCP server that declares neither a command nor a URL.
	ErrWorkspaceServer = errors.New("mcp server declares no command")
	// ErrWorkspacePath reports a workspace file that is not a regular file, such as a link or a folder.
	ErrWorkspacePath = errors.New("workspace file is not a regular file")
)

type workspacePreparer struct{}

func (workspacePreparer) PrepareWorkspace(_ context.Context, workspace contracts.Workspace) error {
	if workspace.Dir == "" {
		return ErrWorkspaceDirEmpty
	}
	if err := os.MkdirAll(workspace.Dir, workspaceDirMode); err != nil {
		return err
	}
	root, err := os.OpenRoot(workspace.Dir)
	if err != nil {
		return err
	}
	if err := writeWorkspaceFiles(root, workspace); err != nil {
		return errors.Join(err, root.Close())
	}
	return root.Close()
}

func writeWorkspaceFiles(root *os.Root, workspace contracts.Workspace) error {
	if err := writeConfig(root, workspace); err != nil {
		return fmt.Errorf("codex config: %w", err)
	}
	if err := writeAgents(root, workspace.Instructions); err != nil {
		return fmt.Errorf("agents: %w", err)
	}
	return nil
}

func writeConfig(root *os.Root, workspace contracts.Workspace) error {
	content, err := renderMCPServers(workspace.Servers, workspace.RequireServers)
	if err != nil {
		return err
	}
	return writeWorkspaceFile(root, workspaceConfigRelative, []byte(content))
}

func renderMCPServers(servers []contracts.MCPServer, required bool) (string, error) {
	tables := make([]string, 0, len(servers))
	for idx := range servers {
		if servers[idx].Disabled || !required && byURL(&servers[idx]) {
			continue
		}
		table, err := mcpServerTable(&servers[idx])
		if err != nil {
			return "", err
		}
		tables = append(tables, table)
	}
	return strings.Join(tables, "\n"), nil
}

func byURL(server *contracts.MCPServer) bool {
	return server.Command == "" && server.URL != ""
}

func mcpServerTable(server *contracts.MCPServer) (string, error) {
	if byURL(server) {
		return "", &contracts.UnsupportedServerError{Backend: usageName, Server: server.Name, Transport: urlTransport}
	}
	if server.Command == "" {
		return "", fmt.Errorf("%w: %s", ErrWorkspaceServer, server.Name)
	}
	lines := []string{"[mcp_servers." + tomlKey(server.Name) + "]", "command = " + tomlString(server.Command)}
	if len(server.EnvForward) > 0 {
		lines = append(lines, "env_vars = "+tomlArray(server.EnvForward))
	}
	if len(server.Args) > 0 {
		lines = append(lines, "args = "+tomlArray(server.Args))
	}
	if server.ToolTimeout > 0 {
		lines = append(lines, "tool_timeout_sec = "+strconv.FormatInt(int64((server.ToolTimeout+time.Second-1)/time.Second), 10))
	}
	if len(server.Env) == 0 {
		return strings.Join(lines, "\n") + "\n", nil
	}
	lines = append(lines, "", "[mcp_servers."+tomlKey(server.Name)+".env]")
	for _, key := range slices.Sorted(maps.Keys(server.Env)) {
		lines = append(lines, tomlKey(key)+" = "+tomlString(server.Env[key]))
	}
	return strings.Join(lines, "\n") + "\n", nil
}

func tomlKey(key string) string {
	if key != "" && strings.IndexFunc(key, notBareKeyRune) < 0 {
		return key
	}
	return tomlString(key)
}

func notBareKeyRune(character rune) bool {
	isLetter := (character >= 'a' && character <= 'z') || (character >= 'A' && character <= 'Z')
	isDigit := character >= '0' && character <= '9'
	return !isLetter && !isDigit && character != '_' && character != '-'
}

func tomlArray(values []string) string {
	quoted := make([]string, 0, len(values))
	for _, value := range values {
		quoted = append(quoted, tomlString(value))
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

func tomlString(value string) string {
	escaped := make([]string, 0, len(value))
	for _, character := range value {
		escaped = append(escaped, tomlEscape(character))
	}
	return `"` + strings.Join(escaped, "") + `"`
}

func tomlEscape(character rune) string {
	switch character {
	case '\\':
		return `\\`
	case '"':
		return `\"`
	case '\b':
		return `\b`
	case '\t':
		return `\t`
	case '\n':
		return `\n`
	case '\f':
		return `\f`
	case '\r':
		return `\r`
	}
	if character < 0x20 || character == 0x7f {
		return fmt.Sprintf(`\u%04X`, character)
	}
	return string(character)
}

func writeAgents(root *os.Root, instructions contracts.Instructions) error {
	if instructions.Persona == "" && instructions.User == nil {
		return nil
	}
	content := instructions.Persona
	if instructions.User != nil {
		content += userNotesHeading + *instructions.User
	}
	return writeWorkspaceFile(root, workspaceAgentsRelative, []byte(content))
}

func writeWorkspaceFile(root *os.Root, relative string, content []byte) error {
	if err := root.MkdirAll(filepath.Dir(relative), workspaceDirMode); err != nil {
		return err
	}
	if err := refuseNonRegular(root, relative); err != nil {
		return err
	}
	staged := relative + workspaceStagingSuffix
	if err := root.Remove(staged); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := writeStagedFile(root, staged, content); err != nil {
		return errors.Join(err, root.Remove(staged))
	}
	return root.Rename(staged, relative)
}

func refuseNonRegular(root *os.Root, relative string) error {
	info, err := root.Lstat(relative)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s: %w", relative, ErrWorkspacePath)
	}
	return nil
}

func writeStagedFile(root *os.Root, staged string, content []byte) error {
	file, err := root.OpenFile(staged, os.O_WRONLY|os.O_CREATE|os.O_EXCL, workspaceFileMode)
	if err != nil {
		return err
	}
	if _, err := file.Write(content); err != nil {
		return errors.Join(err, file.Close())
	}
	return file.Close()
}
