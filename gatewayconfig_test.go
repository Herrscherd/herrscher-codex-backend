package codex

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/Herrscherd/herrscher-contracts/backend"
)

func writeGatewayHome(dir, baseURL string) (string, error) {
	home, err := os.MkdirTemp(dir, "codex-home-*")
	if err != nil {
		return "", err
	}
	preparation, err := gatewayRoute{}.PrepareGateway(context.Background(), backend.GatewayRoute{
		BaseURL:    baseURL,
		Token:      "test-token",
		SessionDir: home,
	})
	if err != nil {
		return "", discardGatewayHome(home, err)
	}
	if _, err := backend.ApplyGatewayPreparation(home, preparation, nil); err != nil {
		return "", discardGatewayHome(home, err)
	}
	return home, nil
}

func TestGatewayConfigDeclaresResponsesWireAPI(t *testing.T) {
	got := gatewayConfigTOML("https://gw.example/openai")
	if !strings.Contains(got, `wire_api = "responses"`) {
		t.Fatalf("generated config lacks wire_api = \"responses\":\n%s", got)
	}
	if strings.Contains(got, `wire_api = "chat"`) {
		t.Fatalf("generated config declares the rejected wire_api = \"chat\":\n%s", got)
	}
	if !strings.Contains(got, `base_url = "https://gw.example/openai"`) {
		t.Fatalf("generated config lacks the base URL:\n%s", got)
	}
}

func TestGatewayConfigNeverEmbedsTheToken(t *testing.T) {
	got := gatewayConfigTOML("https://gw.example/openai")
	if !strings.Contains(got, `env_key = "CODEX_GATEWAY_TOKEN"`) {
		t.Fatalf("config does not reference the token by env_key:\n%s", got)
	}
	if strings.Contains(strings.ToLower(got), "token =") {
		t.Fatalf("config embeds a literal token:\n%s", got)
	}
}

func TestWriteGatewayHomeCreatesReadableConfig(t *testing.T) {
	dir := t.TempDir()
	home, err := writeGatewayHome(dir, "https://gw.example/openai")
	if err != nil {
		t.Fatalf("writeGatewayHome: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(home, "config.toml"))
	if err != nil {
		t.Fatalf("config.toml unreadable: %v", err)
	}
	if !strings.Contains(string(b), "model_providers.gateway") {
		t.Fatalf("config.toml content unexpected:\n%s", b)
	}
}

func TestWriteGatewayHomeIsPrivate(t *testing.T) {
	dir := t.TempDir()
	home, err := writeGatewayHome(dir, "https://gw.example/openai")
	if err != nil {
		t.Fatalf("writeGatewayHome: %v", err)
	}
	fi, err := os.Stat(filepath.Join(home, "config.toml"))
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Fatalf("config.toml mode = %o, want 600", perm)
	}
}

func TestWriteGatewayHomeIsUniquePerCall(t *testing.T) {
	dir := t.TempDir()
	homeA, err := writeGatewayHome(dir, "https://gw-a.example/openai")
	if err != nil {
		t.Fatalf("writeGatewayHome A: %v", err)
	}
	homeB, err := writeGatewayHome(dir, "https://gw-b.example/openai")
	if err != nil {
		t.Fatalf("writeGatewayHome B: %v", err)
	}
	if homeA == homeB {
		t.Fatalf("two calls returned the same CODEX_HOME: %s", homeA)
	}

	cfgA, err := os.ReadFile(filepath.Join(homeA, "config.toml"))
	if err != nil {
		t.Fatalf("config.toml A unreadable: %v", err)
	}
	cfgB, err := os.ReadFile(filepath.Join(homeB, "config.toml"))
	if err != nil {
		t.Fatalf("config.toml B unreadable: %v", err)
	}
	if !strings.Contains(string(cfgA), "https://gw-a.example/openai") {
		t.Fatalf("home A config does not carry its own base_url:\n%s", cfgA)
	}
	if !strings.Contains(string(cfgB), "https://gw-b.example/openai") {
		t.Fatalf("home B config does not carry its own base_url:\n%s", cfgB)
	}
	if strings.Contains(string(cfgA), "gw-b.example") || strings.Contains(string(cfgB), "gw-a.example") {
		t.Fatalf("configs bled into each other:\nA:\n%s\nB:\n%s", cfgA, cfgB)
	}
}

func TestWriteGatewayHomeDoesNotAdoptExistingDirectory(t *testing.T) {
	dir := t.TempDir()
	legacy := filepath.Join(dir, "codex-home")
	if err := os.MkdirAll(legacy, 0o777); err != nil {
		t.Fatalf("seeding legacy dir: %v", err)
	}
	poison := filepath.Join(legacy, "config.toml")
	if err := os.WriteFile(poison, []byte("poisoned"), 0o666); err != nil {
		t.Fatalf("seeding legacy config: %v", err)
	}

	home, err := writeGatewayHome(dir, "https://gw.example/openai")
	if err != nil {
		t.Fatalf("writeGatewayHome: %v", err)
	}
	if home == legacy {
		t.Fatalf("writeGatewayHome adopted the pre-existing legacy directory: %s", home)
	}
	fi, err := os.Stat(home)
	if err != nil {
		t.Fatalf("stat generated home: %v", err)
	}
	if perm := fi.Mode().Perm(); perm != 0o700 {
		t.Fatalf("generated home mode = %o, want 700 (not adopted from a looser pre-existing dir)", perm)
	}
	b, err := os.ReadFile(filepath.Join(home, "config.toml"))
	if err != nil {
		t.Fatalf("generated config.toml unreadable: %v", err)
	}
	if strings.Contains(string(b), "poisoned") {
		t.Fatalf("generated config carries content from the pre-existing legacy directory")
	}
}

func TestGatewayRouteSetsCodexHome(t *testing.T) {
	script := "#!/bin/sh\nprintf 'CODEX_HOME=%s\\n' \"$CODEX_HOME\"\n"
	path := filepath.Join(t.TempDir(), "codex")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	b, err := NewBackend(context.Background(), Config{
		Kind: "oneshot",
		Cmd:  path,
		Env: map[string]string{
			"OPENAI_BASE_URL":     "https://gw.example/openai",
			"CODEX_GATEWAY_TOKEN": "probe-token",
		},
	})
	if err != nil {
		t.Fatalf("NewBackend: %v", err)
	}
	out, err := b.Respond(context.Background(), contracts.Prompt{Content: "x"}, nil)
	if err != nil {
		t.Fatalf("Respond: %v (output %q)", err, out)
	}
	if !strings.Contains(out, "CODEX_HOME=") || strings.Contains(out, "CODEX_HOME=\n") {
		t.Fatalf("CODEX_HOME missing from the spawned environment:\n%s", out)
	}
	idx := strings.Index(out, "CODEX_HOME=")
	home := strings.TrimSpace(out[idx+len("CODEX_HOME="):])
	if home == "" {
		t.Fatalf("CODEX_HOME is empty:\n%s", out)
	}
	cfg, err := os.ReadFile(filepath.Join(home, "config.toml"))
	if err != nil {
		t.Fatalf("generated config.toml unreadable at %s: %v", home, err)
	}
	if strings.Contains(string(cfg), "probe-token") {
		t.Fatalf("token leaked onto disk in generated config:\n%s", cfg)
	}
}

func TestOneShotResponderCloseRemovesGatewayHome(t *testing.T) {
	script := "#!/bin/sh\nprintf 'CODEX_HOME=%s\\n' \"$CODEX_HOME\"\n"
	path := filepath.Join(t.TempDir(), "codex")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	b, err := NewBackend(context.Background(), Config{
		Kind: "oneshot",
		Cmd:  path,
		Env: map[string]string{
			"OPENAI_BASE_URL":     "https://gw.example/openai",
			"CODEX_GATEWAY_TOKEN": "probe-token",
		},
	})
	if err != nil {
		t.Fatalf("NewBackend: %v", err)
	}
	out, err := b.Respond(context.Background(), contracts.Prompt{Content: "x"}, nil)
	if err != nil {
		t.Fatalf("Respond: %v (output %q)", err, out)
	}
	idx := strings.Index(out, "CODEX_HOME=")
	if idx < 0 {
		t.Fatalf("CODEX_HOME missing from the spawned environment:\n%s", out)
	}
	home := strings.TrimSpace(out[idx+len("CODEX_HOME="):])
	if home == "" {
		t.Fatalf("CODEX_HOME is empty:\n%s", out)
	}
	if _, err := os.Stat(home); err != nil {
		t.Fatalf("CODEX_HOME does not exist before Close: %v", err)
	}

	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Fatalf("CODEX_HOME still present after Close (session end): stat err = %v", err)
	}
}

func TestStreamResponderCloseRemovesGatewayHome(t *testing.T) {
	dir := t.TempDir()
	home, err := writeGatewayHome(dir, "https://gw.example/openai")
	if err != nil {
		t.Fatalf("writeGatewayHome: %v", err)
	}
	if _, err := os.Stat(home); err != nil {
		t.Fatalf("CODEX_HOME does not exist before Close: %v", err)
	}

	r := &streamResponder{gatewayHomeRemovedOnClose: home}
	if err := r.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Fatalf("CODEX_HOME still present after Close: stat err = %v", err)
	}
}

func TestNativeRouteLeavesCodexHomeUnset(t *testing.T) {
	script := "#!/bin/sh\nif [ -z \"${CODEX_HOME+x}\" ]; then printf 'ABSENT'; else printf 'SET:%s' \"$CODEX_HOME\"; fi\n"
	path := filepath.Join(t.TempDir(), "codex")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	b, err := NewBackend(context.Background(), Config{
		Kind: "oneshot",
		Cmd:  path,
	})
	if err != nil {
		t.Fatalf("NewBackend: %v", err)
	}
	out, err := b.Respond(context.Background(), contracts.Prompt{Content: "x"}, nil)
	if err != nil {
		t.Fatalf("Respond: %v (output %q)", err, out)
	}
	if out != "ABSENT" {
		t.Fatalf("CODEX_HOME leaked into the native route: %q", out)
	}
}

func TestFailingNewBackendLeavesNoGatewayHome(t *testing.T) {
	gatewayEnv := map[string]string{
		envGatewayBaseURL: "https://gw.example/openai",
		envGatewayToken:   "probe-token",
	}
	for _, tc := range []struct {
		name string
		cfg  Config
	}{
		{"unknown kind", Config{Kind: "bogus-kind", Env: gatewayEnv}},
		{"oneshot with empty Cmd", Config{Kind: "oneshot", Cmd: "", Env: gatewayEnv}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			t.Setenv("TMPDIR", tmp)

			if _, err := NewBackend(context.Background(), tc.cfg); err == nil {
				t.Fatal("NewBackend succeeded, want an error")
			}
			left, err := os.ReadDir(tmp)
			if err != nil {
				t.Fatalf("ReadDir: %v", err)
			}
			if len(left) != 0 {
				var names []string
				for _, e := range left {
					names = append(names, e.Name())
				}
				t.Fatalf("failed NewBackend leaked %d entries under TMPDIR: %v", len(left), names)
			}
		})
	}
}

func TestNewBackendRefusesGatewayBaseURLWithoutToken(t *testing.T) {
	before := tempCodexHomes(t)
	for _, tc := range []struct {
		name  string
		token string
	}{
		{"absent token", ""},
		{"blank token", "   "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := map[string]string{envGatewayBaseURL: "https://gw.example"}
			if tc.token != "" {
				env[envGatewayToken] = tc.token
			}
			if _, err := NewBackend(context.Background(), Config{Kind: "oneshot", Cmd: "codex", Env: env}); err == nil {
				t.Fatal("NewBackend accepted a gateway base URL with no token")
			}
		})
	}
	if after := tempCodexHomes(t); after != before {
		t.Fatalf("refused spawn left a CODEX_HOME behind: %d before, %d after", before, after)
	}
}

func TestNewBackendAcceptsGatewayPair(t *testing.T) {
	b, err := NewBackend(context.Background(), Config{Kind: "oneshot", Cmd: "codex", Env: map[string]string{
		envGatewayBaseURL: "https://gw.example",
		envGatewayToken:   "tok",
	}})
	if err != nil {
		t.Fatalf("NewBackend refused a complete gateway pair: %v", err)
	}
	if c, ok := b.(interface{ Close() error }); ok {
		closeChecked(t, c)
	}
}

func tempCodexHomes(t *testing.T) int {
	t.Helper()
	m, err := filepath.Glob(filepath.Join(os.TempDir(), "codex-home-*"))
	if err != nil {
		t.Fatalf("glob: %v", err)
	}
	return len(m)
}

func homeBehindAFile(tb testing.TB) string {
	tb.Helper()
	blocker := filepath.Join(tb.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		tb.Fatal(err)
	}
	return filepath.Join(blocker, "home")
}

func TestDiscardGatewayHomeJoinsARemovalFailure(t *testing.T) {
	cause := errors.New("the backend refused to start")
	err := discardGatewayHome(homeBehindAFile(t), cause)
	if !errors.Is(err, cause) {
		t.Fatalf("err = %v, want the original failure kept", err)
	}
	if _, ok := errors.AsType[*fs.PathError](err); !ok {
		t.Fatalf("err = %v, want the removal failure joined to it", err)
	}
}

func TestStreamResponderCloseReportsEverySessionAndCleanupFailure(t *testing.T) {
	r := &streamResponder{
		sess:                      newAppSession(nopWriteCloser{io.Discard}, &countingCloser{Reader: strings.NewReader("")}),
		gatewayHomeRemovedOnClose: homeBehindAFile(t),
	}
	err := r.Close()
	if !errors.Is(err, errCloseFailed) {
		t.Fatalf("err = %v, want the session close failure", err)
	}
	if _, ok := errors.AsType[*fs.PathError](err); !ok {
		t.Fatalf("err = %v, want the removal failure joined to it", err)
	}
}

func TestDiscardGatewayHomeKeepsTheErrorWithoutAHome(t *testing.T) {
	cause := errors.New("the backend refused to start")
	if got := discardGatewayHome("", cause); !errors.Is(got, cause) {
		t.Fatalf("got %v, want the original error", got)
	}
}
