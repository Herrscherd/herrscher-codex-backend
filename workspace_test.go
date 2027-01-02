package codex

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Herrscherd/herrscher-backend-kit/workspace"
	"github.com/Herrscherd/herrscher-contracts/backend"
)

func prepareWorkspaceIn(t *testing.T, session backend.Workspace) string {
	t.Helper()
	dir := t.TempDir()
	session.Dir = dir
	if err := (workspacePreparer{}).PrepareWorkspace(context.Background(), session); err != nil {
		t.Fatalf("PrepareWorkspace: %v", err)
	}
	return dir
}

func readWorkspaceFile(t *testing.T, dir, relative string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, relative))
	if err != nil {
		t.Fatalf("read %s: %v", relative, err)
	}
	return string(raw)
}

func stringPointer(value string) *string {
	return &value
}

func TestWorkspaceWritesCodexConfigForCommandServers(t *testing.T) {
	dir := prepareWorkspaceIn(t, backend.Workspace{
		Servers: []backend.MCPServer{
			{Name: "docs", Command: "npx", Args: []string{"-y", "docs-mcp"}, Env: map[string]string{"TOKEN": "abc", "A_B": "1"}},
			{Name: "off", Command: "/usr/bin/off", Disabled: true},
			{Name: "fs", Command: "/usr/bin/fs"},
		},
	})
	want := "[mcp_servers.docs]\n" +
		"command = \"npx\"\n" +
		"args = [\"-y\", \"docs-mcp\"]\n" +
		"\n" +
		"[mcp_servers.docs.env]\n" +
		"A_B = \"1\"\n" +
		"TOKEN = \"abc\"\n" +
		"\n" +
		"[mcp_servers.fs]\n" +
		"command = \"/usr/bin/fs\"\n"
	if got := readWorkspaceFile(t, dir, ".codex/config.toml"); got != want {
		t.Fatalf("config.toml =\n%s\nwant\n%s", got, want)
	}
}

func TestWorkspaceForwardsNamedEnvironmentToCommandServer(t *testing.T) {
	dir := prepareWorkspaceIn(t, backend.Workspace{
		Servers: []backend.MCPServer{
			{Name: "relay", Command: "/usr/bin/herrscher", Args: []string{"mcp", "relay", "docs", "https://x"}, EnvForward: []string{"HERRSCHER_SESSION", "HERRSCHER_SESSION_TOKEN"}},
		},
	})
	want := "[mcp_servers.relay]\n" +
		"command = \"/usr/bin/herrscher\"\n" +
		"env_vars = [\"HERRSCHER_SESSION\", \"HERRSCHER_SESSION_TOKEN\"]\n" +
		"args = [\"mcp\", \"relay\", \"docs\", \"https://x\"]\n"
	if got := readWorkspaceFile(t, dir, ".codex/config.toml"); got != want {
		t.Fatalf("config.toml =\n%s\nwant\n%s", got, want)
	}
}

func TestWorkspaceGivesACommandServerItsToolTimeoutInWholeSeconds(t *testing.T) {
	dir := prepareWorkspaceIn(t, backend.Workspace{
		Servers: []backend.MCPServer{
			{Name: "slow", Command: "/usr/bin/slow", ToolTimeout: 35 * time.Minute},
			{Name: "brief", Command: "/usr/bin/brief", ToolTimeout: 1500 * time.Millisecond},
		},
	})
	want := "[mcp_servers.slow]\n" +
		"command = \"/usr/bin/slow\"\n" +
		"tool_timeout_sec = 2100\n" +
		"\n" +
		"[mcp_servers.brief]\n" +
		"command = \"/usr/bin/brief\"\n" +
		"tool_timeout_sec = 2\n"
	if got := readWorkspaceFile(t, dir, ".codex/config.toml"); got != want {
		t.Fatalf("config.toml =\n%s\nwant\n%s", got, want)
	}
}

func TestWorkspaceEscapesTOMLValues(t *testing.T) {
	dir := prepareWorkspaceIn(t, backend.Workspace{
		Servers: []backend.MCPServer{{
			Name:    "a.b",
			Command: "say \"hi\"\n",
			Args:    []string{"x\ty"},
			Env:     map[string]string{"k\"": "v\\"},
		}},
	})
	want := "[mcp_servers.\"a.b\"]\n" +
		"command = \"say \\\"hi\\\"\\n\"\n" +
		"args = [\"x\\ty\"]\n" +
		"\n" +
		"[mcp_servers.\"a.b\".env]\n" +
		"\"k\\\"\" = \"v\\\\\"\n"
	if got := readWorkspaceFile(t, dir, ".codex/config.toml"); got != want {
		t.Fatalf("config.toml =\n%s\nwant\n%s", got, want)
	}
}

func TestWorkspaceWritesEmptyConfigWithoutServers(t *testing.T) {
	dir := prepareWorkspaceIn(t, backend.Workspace{})
	if got := readWorkspaceFile(t, dir, ".codex/config.toml"); got != "" {
		t.Fatalf("config.toml = %q, want empty", got)
	}
}

func urlAndCommandServers() []backend.MCPServer {
	return []backend.MCPServer{
		{Name: "remote", URL: "https://example.test/mcp"},
		{Name: "docs", Command: "docs-mcp"},
	}
}

func TestWorkspaceRefusesAURLServerTheHostRequires(t *testing.T) {
	err := (workspacePreparer{}).PrepareWorkspace(context.Background(), backend.Workspace{
		Dir:            t.TempDir(),
		RequireServers: true,
		Servers:        urlAndCommandServers(),
	})
	refused, ok := errors.AsType[*backend.UnsupportedServerError](err)
	if !ok || refused.Server != "remote" || refused.Transport != "http" || refused.Backend != "Codex" {
		t.Fatalf("err = %v, want the unsupported server named", err)
	}
}

func TestWorkspaceLeavesOutAURLServerTheHostDoesNotRequire(t *testing.T) {
	dir := prepareWorkspaceIn(t, backend.Workspace{Servers: urlAndCommandServers()})
	if got, want := readWorkspaceFile(t, dir, ".codex/config.toml"), "[mcp_servers.docs]\ncommand = \"docs-mcp\"\n"; got != want {
		t.Fatalf("config.toml = %q, want %q", got, want)
	}
}

func TestWorkspaceIgnoresDisabledURLServer(t *testing.T) {
	dir := prepareWorkspaceIn(t, backend.Workspace{
		Servers: []backend.MCPServer{{Name: "remote", URL: "https://example.test/mcp", Disabled: true}},
	})
	if got := readWorkspaceFile(t, dir, ".codex/config.toml"); got != "" {
		t.Fatalf("config.toml = %q, want empty", got)
	}
}

func TestWorkspaceRefusesServerWithoutCommand(t *testing.T) {
	err := (workspacePreparer{}).PrepareWorkspace(context.Background(), backend.Workspace{
		Dir:     t.TempDir(),
		Servers: []backend.MCPServer{{Name: "empty"}},
	})
	if !errors.Is(err, ErrWorkspaceServer) {
		t.Fatalf("err = %v, want ErrWorkspaceServer", err)
	}
}

func TestWorkspaceAgentsIsPersonaWithoutUserNotes(t *testing.T) {
	dir := prepareWorkspaceIn(t, backend.Workspace{
		Instructions: backend.Instructions{Persona: "Tu es Herrscher."},
	})
	if got := readWorkspaceFile(t, dir, "AGENTS.md"); got != "Tu es Herrscher." {
		t.Fatalf("AGENTS.md = %q, want the persona alone", got)
	}
}

func TestWorkspaceAgentsAppendsUserNotes(t *testing.T) {
	dir := prepareWorkspaceIn(t, backend.Workspace{
		Instructions: backend.Instructions{Persona: "Tu es Herrscher.", User: stringPointer("Shan aime le vert.")},
	})
	want := "Tu es Herrscher.\n\n# User\n\nShan aime le vert."
	if got := readWorkspaceFile(t, dir, "AGENTS.md"); got != want {
		t.Fatalf("AGENTS.md = %q, want %q", got, want)
	}
}

func TestWorkspaceAgentsKeepsEmptyUserNotes(t *testing.T) {
	dir := prepareWorkspaceIn(t, backend.Workspace{
		Instructions: backend.Instructions{Persona: "Tu es Herrscher.", User: stringPointer("")},
	})
	want := "Tu es Herrscher.\n\n# User\n\n"
	if got := readWorkspaceFile(t, dir, "AGENTS.md"); got != want {
		t.Fatalf("AGENTS.md = %q, want %q", got, want)
	}
}

func TestWorkspaceRewriteIsIdempotent(t *testing.T) {
	session := backend.Workspace{
		Servers:      []backend.MCPServer{{Name: "docs", Command: "npx"}},
		Instructions: backend.Instructions{Persona: "Tu es Herrscher.", User: stringPointer("notes")},
	}
	dir := prepareWorkspaceIn(t, session)
	first := readWorkspaceFile(t, dir, ".codex/config.toml") + readWorkspaceFile(t, dir, "AGENTS.md")
	session.Dir = dir
	if err := (workspacePreparer{}).PrepareWorkspace(context.Background(), session); err != nil {
		t.Fatalf("second PrepareWorkspace: %v", err)
	}
	second := readWorkspaceFile(t, dir, ".codex/config.toml") + readWorkspaceFile(t, dir, "AGENTS.md")
	if first != second {
		t.Fatalf("rewrite changed the files:\n%s\n---\n%s", first, second)
	}
	if _, err := os.Stat(filepath.Join(dir, "AGENTS.md.staging")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("staging file left behind: %v", err)
	}
}

func TestWorkspaceReportsAgentsWriteFailure(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "AGENTS.md"), 0o700); err != nil {
		t.Fatal(err)
	}
	err := (workspacePreparer{}).PrepareWorkspace(context.Background(), backend.Workspace{Dir: dir, Instructions: backend.Instructions{Persona: "Tu es Rho."}})
	if !errors.Is(err, workspace.ErrNotRegular) {
		t.Fatalf("err = %v, want workspace.ErrNotRegular", err)
	}
	if !strings.Contains(err.Error(), "agents:") {
		t.Fatalf("err = %v, want the agents step named", err)
	}
}

func TestWorkspaceReportsConfigWriteFailure(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".codex"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	err := (workspacePreparer{}).PrepareWorkspace(context.Background(), backend.Workspace{
		Dir:     dir,
		Servers: []backend.MCPServer{{Name: "docs", Command: "npx"}},
	})
	if err == nil || !strings.Contains(err.Error(), "codex config:") {
		t.Fatalf("err = %v, want the config step named", err)
	}
}

func TestWorkspaceRequiresDirectory(t *testing.T) {
	err := (workspacePreparer{}).PrepareWorkspace(context.Background(), backend.Workspace{})
	if !errors.Is(err, workspace.ErrNoDirectory) {
		t.Fatalf("err = %v, want workspace.ErrNoDirectory", err)
	}
}

func TestDeclarationOwnsTheWorkspaceFiles(t *testing.T) {
	declaration := backendDeclaration()
	if declaration.Workspace == nil {
		t.Fatal("declaration has no workspace preparer")
	}
	want := []string{".codex/config.toml", "AGENTS.md"}
	if !slices.Equal(declaration.Owned.Worktree, want) {
		t.Fatalf("Owned.Worktree = %v, want %v", declaration.Owned.Worktree, want)
	}
}

func TestDeclaredMCPFileHoldsTheServersUnderTheDeclaredSection(t *testing.T) {
	declared := backendDeclaration().MCPFiles
	dir := prepareWorkspaceIn(t, backend.Workspace{Servers: []backend.MCPServer{{Name: "docs", Command: "docs-mcp"}}})
	if raw := readWorkspaceFile(t, dir, declared.Worktree); !strings.Contains(raw, declared.Section) || !strings.Contains(raw, "docs-mcp") {
		t.Fatalf("%s =\n%s\nwant docs-mcp under %s", declared.Worktree, raw, declared.Section)
	}
}
