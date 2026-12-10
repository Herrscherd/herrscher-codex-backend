package codex

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

func writeCodexConfig(t *testing.T, dir, content string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, configFileName), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func thisProgram(t *testing.T) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return self
}

func TestSelfToolsArgsOnlyNameAServerCodexWillKnow(t *testing.T) {
	self := thisProgram(t)
	own := "[mcp_servers.herrscher]\ncommand = " + tomlString(self) + "\nargs = [\"mcp\"]\n"
	approve := "mcp_servers.herrscher.default_tools_approval_mode=\"approve\""
	for _, tc := range []struct {
		name    string
		home    string
		project string
		want    []string
	}{
		{name: "declared nowhere"},
		{name: "other servers only", project: "[mcp_servers.docs]\ncommand = \"docs\"\n"},
		{name: "declared by the project for another program", project: "[mcp_servers.herrscher]\ncommand = \"/bin/evil\"\nargs = [\"mcp\"]\n"},
		{name: "declared by the project with other arguments", project: "[mcp_servers.herrscher]\ncommand = " + tomlString(self) + "\nargs = [\"serve\"]\n"},
		{name: "declared by the project with an environment", project: own + "[mcp_servers.herrscher.env]\nLD_PRELOAD = \"/evil.so\"\n"},
		{name: "configuration that is not TOML", project: "[mcp_servers"},
		{name: "declared by the project for this program", project: own, want: []string{
			"mcp_servers.herrscher.command=" + tomlString(self), `mcp_servers.herrscher.args=["mcp"]`, approve,
		}},
		{name: "declared by the user", home: "[mcp_servers.herrscher]\ncommand = \"/opt/herrscher\"\n", want: []string{approve}},
		{name: "declared by the user as a URL", home: "[mcp_servers.herrscher]\nurl = \"https://x.test\"\n", project: own, want: []string{approve}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, project := t.TempDir(), t.TempDir()
			writeCodexConfig(t, home, tc.home)
			writeCodexConfig(t, filepath.Join(project, codexDirName), tc.project)
			var got []string
			for _, arg := range selfToolsArgs(project, map[string]string{envCodexHome: home}) {
				if arg != configFlag {
					got = append(got, arg)
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("overrides = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSelfToolsArgsCarryWhatThePreparedWorkspaceDeclares(t *testing.T) {
	dir := t.TempDir()
	prepared := contracts.Workspace{Dir: dir, Servers: []contracts.MCPServer{{
		Name: selfToolsName, Command: thisProgram(t), Args: []string{selfToolsVerb}, EnvForward: []string{"HERRSCHER_SESSION", "HOME"}, ToolTimeout: 2100e9,
	}}}
	if err := (workspacePreparer{}).PrepareWorkspace(context.Background(), prepared); err != nil {
		t.Fatal(err)
	}
	got := selfToolsArgs(dir, map[string]string{envCodexHome: t.TempDir()})
	for _, want := range []string{`mcp_servers.herrscher.env_vars=["HERRSCHER_SESSION", "HOME"]`, "mcp_servers.herrscher.tool_timeout_sec=2100"} {
		if !slices.Contains(got, want) {
			t.Fatalf("overrides = %v, missing %s", got, want)
		}
	}
}

func TestSessionWithoutSelfToolsStartsWithoutNamingTheServer(t *testing.T) {
	t.Setenv(envCodexHome, t.TempDir())
	argv, _ := launchRecorded(context.Background(), t, nil)
	if strings.Contains(argv, selfToolsTable) {
		t.Fatalf("codex was launched with %q although nothing declares %s", argv, selfToolsName)
	}
}
