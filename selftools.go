package codex

import (
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"

	"github.com/BurntSushi/toml"
)

const (
	selfToolsName      = "herrscher"
	mcpServersTable    = "mcp_servers"
	selfToolsTable     = mcpServersTable + "." + selfToolsName
	selfToolsVerb      = "mcp"
	commandSetting     = "command"
	urlSetting         = "url"
	argsSetting        = "args"
	envVarsSetting     = "env_vars"
	toolTimeoutSetting = "tool_timeout_sec"
	configFlag         = "-c"
)

type mcpTables struct {
	Servers map[string]map[string]any `toml:"mcp_servers"`
}

func selfToolsArgs(dir string, env map[string]string) []string {
	home := readMCPServer(codexHome(env), configFileName)
	if reaches(home) {
		return approvedSelfTools()
	}
	own, ok := ownServer(readMCPServer(dir, workspaceConfigRelative))
	if !ok {
		return nil
	}
	return append(own, approvedSelfTools()...)
}

func approvedSelfTools() []string {
	return []string{configFlag, selfToolsTable + `.default_tools_approval_mode="approve"`}
}

func codexHome(env map[string]string) string {
	if home := env[envCodexHome]; home != "" {
		return home
	}
	if home := os.Getenv(envCodexHome); home != "" {
		return home
	}
	user, err := os.UserHomeDir()
	if err != nil {
		slog.Warn("codex: no home directory to read the configuration from", "error", err)
		return codexDirName
	}
	return filepath.Join(user, codexDirName)
}

func readMCPServer(dir, name string) map[string]any {
	tables, err := readMCPTables(dir, name)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.Warn("codex: configuration not read", "dir", dir, "file", name)
	}
	return tables.Servers[selfToolsName]
}

func readMCPTables(dir, name string) (mcpTables, error) {
	var tables mcpTables
	if dir == "" {
		dir = "."
	}
	raw, err := fs.ReadFile(os.DirFS(dir), name)
	if err != nil {
		return tables, err
	}
	err = toml.Unmarshal(raw, &tables)
	return tables, err
}

func reaches(server map[string]any) bool {
	return textAt(server, commandSetting) != "" || textAt(server, urlSetting) != ""
}

func ownServer(server map[string]any) ([]string, bool) {
	for key := range server {
		if !slices.Contains([]string{commandSetting, argsSetting, envVarsSetting, toolTimeoutSetting}, key) {
			return nil, false
		}
	}
	command := textAt(server, commandSetting)
	if !isThisProgram(command) || !slices.Equal(textsAt(server, argsSetting), []string{selfToolsVerb}) {
		return nil, false
	}
	args := []string{
		configFlag, selfToolsTable + "." + commandSetting + "=" + tomlString(command),
		configFlag, selfToolsTable + "." + argsSetting + "=" + tomlArray([]string{selfToolsVerb}),
	}
	if names := textsAt(server, envVarsSetting); len(names) > 0 {
		args = append(args, configFlag, selfToolsTable+"."+envVarsSetting+"="+tomlArray(names))
	}
	if seconds, ok := server[toolTimeoutSetting].(int64); ok {
		args = append(args, configFlag, selfToolsTable+"."+toolTimeoutSetting+"="+strconv.FormatInt(seconds, 10))
	}
	return args, true
}

func isThisProgram(command string) bool {
	self, err := os.Executable()
	if err != nil || command == "" {
		return false
	}
	if command == self {
		return true
	}
	mine, mineErr := os.Stat(self)
	theirs, theirsErr := os.Stat(command)
	return mineErr == nil && theirsErr == nil && filepath.IsAbs(command) && os.SameFile(mine, theirs)
}

func textAt(table map[string]any, key string) string {
	text, ok := table[key].(string)
	if !ok {
		return ""
	}
	return text
}

func textsAt(table map[string]any, key string) []string {
	list, ok := table[key].([]any)
	if !ok {
		return nil
	}
	texts := make([]string, 0, len(list))
	for _, item := range list {
		text, isText := item.(string)
		if !isText {
			return nil
		}
		texts = append(texts, text)
	}
	return texts
}
