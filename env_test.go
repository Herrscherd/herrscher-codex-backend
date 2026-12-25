package codex

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

func TestNativeSpawnInheritsAndInjectionReplaces(t *testing.T) {
	const probeVar = "HERRSCHER_ENV_PROBE"
	path := filepath.Join(t.TempDir(), "codex")
	script := fmt.Sprintf("#!/bin/sh\nprintf 'value=%%s count=%%s\\n' \"$%s\" \"$(env | grep -c '^%s=')\"\n", probeVar, probeVar)
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	run := func(t *testing.T, env map[string]string) string {
		t.Helper()
		b, err := NewBackend(context.Background(), Config{Kind: "oneshot", Cmd: path, Env: env})
		if err != nil {
			t.Fatalf("NewBackend: %v", err)
		}
		out, err := b.Respond(context.Background(), contracts.Prompt{Content: "x"}, nil)
		if err != nil {
			t.Fatalf("Respond: %v (output %q)", err, out)
		}
		return strings.TrimSpace(out)
	}

	t.Run("native spawn inherits the daemon environment", func(t *testing.T) {
		t.Setenv(probeVar, "inherited")
		if got := run(t, nil); got != "value=inherited count=1" {
			t.Fatalf("native child env = %q, want value=inherited count=1", got)
		}
	})

	t.Run("injection replaces rather than appends", func(t *testing.T) {
		t.Setenv(probeVar, "inherited")
		if got := run(t, map[string]string{probeVar: "injected"}); got != "value=injected count=1" {
			t.Fatalf("injected child env = %q, want value=injected count=1", got)
		}
	})
}

func writeEnvProbeScript(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "codex")
	script := "#!/bin/sh\nprintf 'DCTL_MSG=%s DCTL_ATTACHMENTS=%s HERRSCHER_ENV_PROBE=%s\\n' \"$DCTL_MSG\" \"$DCTL_ATTACHMENTS\" \"$HERRSCHER_ENV_PROBE\"\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestConfigCarriesEnvToOneShot(t *testing.T) {
	b, err := NewBackend(context.Background(), Config{
		Kind: "oneshot",
		Cmd:  writeEnvProbeScript(t),
		Env:  map[string]string{"HERRSCHER_ENV_PROBE": "injected"},
	})
	if err != nil {
		t.Fatalf("NewBackend: %v", err)
	}
	out, err := b.Respond(context.Background(), contracts.Prompt{Content: "x"}, nil)
	if err != nil {
		t.Fatalf("Respond: %v (output %q)", err, out)
	}
	if !strings.Contains(out, "HERRSCHER_ENV_PROBE=injected") {
		t.Fatalf("injected variable absent from the child environment:\n%s", out)
	}
}

func TestOneShotKeepsItsOwnVariables(t *testing.T) {
	b, err := NewBackend(context.Background(), Config{
		Kind: "oneshot",
		Cmd:  writeEnvProbeScript(t),
		Env:  map[string]string{"HERRSCHER_ENV_PROBE": "injected"},
	})
	if err != nil {
		t.Fatalf("NewBackend: %v", err)
	}
	out, err := b.Respond(context.Background(), contracts.Prompt{Content: "hello", Author: "someone", Attachments: []string{"/tmp/a.png", "/tmp/b.png"}}, nil)
	if err != nil {
		t.Fatalf("Respond: %v (output %q)", err, out)
	}
	attachments := "/tmp/a.png" + string(os.PathListSeparator) + "/tmp/b.png"
	if !strings.Contains(out, "DCTL_MSG=hello DCTL_ATTACHMENTS="+attachments+" ") {
		t.Fatalf("injection clobbered the backend's own variables:\n%s", out)
	}
}

func TestAnExecRunsInTheWorkingDirectory(t *testing.T) {
	command := filepath.Join(t.TempDir(), "codex")
	if err := os.WriteFile(command, []byte("#!/bin/sh\nprintf here > ran-here\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if _, err := runCmd(t.Context(), command, "", "", dir, false, nil, contracts.Prompt{Content: "x"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "ran-here")); err != nil {
		t.Fatalf("the exec did not run in its working directory: %v", err)
	}
}

func TestASessionStartsInItsDirectoryWithTheInjectedEnv(t *testing.T) {
	const probeVar = "CODEX_STREAM_PROBE"
	script := fmt.Sprintf(`printf '%%s' "${%s-ABSENT}" > probe.txt`, probeVar)
	for name, probe := range map[string]struct {
		env  map[string]string
		want string
	}{
		"injected value reaches the child":    {env: map[string]string{probeVar: "injected"}, want: "injected"},
		"nil env leaves the probe var absent": {want: "ABSENT"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			session, err := startAppSession(t.Context(), t.Context(), []string{"sh", "-c", script}, "", "", dir, false, "", probe.env, nil)
			if err == nil {
				closeChecked(t, session)
				t.Fatal("a server that exits without an answer was accepted")
			}
			got, err := os.ReadFile(filepath.Join(dir, "probe.txt"))
			if err != nil {
				t.Fatalf("the child wrote no probe file in its directory: %v", err)
			}
			if string(got) != probe.want {
				t.Fatalf("probe file contains %q, want %q", got, probe.want)
			}
		})
	}
}
