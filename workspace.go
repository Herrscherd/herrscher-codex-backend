package codex

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Herrscherd/herrscher-backend-kit/workspace"
	contracts "github.com/Herrscherd/herrscher-contracts"
)

const (
	workspaceConfigRelative = codexDirName + "/config.toml"
	urlTransport            = "http"
)

// ErrWorkspaceServer reports an MCP server that declares neither a command nor a URL.
var ErrWorkspaceServer = errors.New("mcp server declares no command")

type workspacePreparer struct{}

func (workspacePreparer) PrepareWorkspace(_ context.Context, session contracts.Workspace) error {
	return workspace.Prepare(session.Dir, func(root *os.Root) error {
		if err := writeConfig(root, session); err != nil {
			return fmt.Errorf("codex config: %w", err)
		}
		if err := workspace.WriteAgents(root, session.Instructions.Persona, session.Instructions.User); err != nil {
			return fmt.Errorf("agents: %w", err)
		}
		return nil
	})
}

func writeConfig(root *os.Root, session contracts.Workspace) error {
	content, err := renderMCPServers(session.Servers, session.RequireServers)
	if err != nil {
		return err
	}
	return workspace.WriteFile(root, workspaceConfigRelative, []byte(content))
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
