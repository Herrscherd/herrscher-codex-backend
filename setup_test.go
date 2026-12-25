package codex

import (
	"context"
	"errors"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/Herrscherd/herrscher-backend-kit/assets"
	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/Herrscherd/herrscher-contracts/i18n/i18ntest"
)

type setupShell struct {
	reply string
	err   error
	stdin []string
	calls []string
}

func (s *setupShell) command(_ context.Context, stdin string, argv ...string) ([]byte, error) {
	s.calls = append(s.calls, strings.Join(argv, " "))
	s.stdin = append(s.stdin, stdin)
	return []byte(s.reply), s.err
}

func TestTheRegisteredSetupIsValid(t *testing.T) {
	plugins := contracts.Default.Plugins()
	found := false
	for index := range plugins {
		if plugins[index].Manifest.Kind != codexName {
			continue
		}
		found = plugins[index].Setup != nil
		if err := contracts.ValidateSetup(&plugins[index]); err != nil {
			t.Fatalf("ValidateSetup = %v, want nil", err)
		}
	}
	if !found {
		t.Fatal("the plugin registers no setup")
	}
	i18ntest.Check(t, assets.Folder{Files: setupFiles, Name: "setup"})
}

func TestSetupLoginReadsTheAccountOfTheCLI(t *testing.T) {
	cases := map[string]struct {
		shell setupShell
		state contracts.SetupState
		name  string
	}{
		"account":    {setupShell{reply: "Logged in using ChatGPT\n"}, contracts.SetupSignedIn, "ChatGPT"},
		"key":        {setupShell{reply: "Logged in using an API key - sk-***\n"}, contracts.SetupSignedIn, "an API key"},
		"signed out": {setupShell{reply: "Not logged in\n", err: errors.New("exit status 1")}, contracts.SetupSignedOut, ""},
		"no CLI":     {setupShell{err: &exec.Error{Name: codexName, Err: exec.ErrNotFound}}, contracts.SetupCommandMissing, codexName},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := checkSetupLogin(t.Context(), contracts.SetupProbe{Command: tc.shell.command})
			if got.State != tc.state || got.Name != tc.name || !slices.Equal(tc.shell.calls, []string{"codex login status"}) {
				t.Fatalf("check = %+v after %q, want state %d and name %q", got, tc.shell.calls, tc.state, tc.name)
			}
		})
	}
}

func TestSetupKeyGoesToTheCLIOnStdinAndIsNeverSaved(t *testing.T) {
	shell := setupShell{reply: "Logged in using an API key - sk-***\n"}
	probe := contracts.SetupProbe{Values: map[string]string{setupFieldKey: "sk-proj-secret"}, Command: shell.command}
	if got := signInWithSetupKey(t.Context(), probe); got.State != contracts.SetupSignedIn {
		t.Fatalf("check = %+v, want signed in", got)
	}
	if !slices.Equal(shell.calls, []string{"codex login --with-api-key", "codex login status"}) || shell.stdin[0] != "sk-proj-secret\n" {
		t.Fatalf("commands = %q with stdin %q, want the key piped on stdin alone", shell.calls, shell.stdin)
	}
	if field := setupDeclaration().Screen.Modes[1].Fields[0]; field.Env != "" || !field.Secret {
		t.Fatalf("field = %+v, want a secret the host never saves", field)
	}
	unused := setupShell{}
	if got := signInWithSetupKey(t.Context(), contracts.SetupProbe{Command: unused.command}); got.State != contracts.SetupKeyEmpty || len(unused.calls) != 0 {
		t.Fatalf("check = %+v after %q, want the empty key refused", got, unused.calls)
	}
}

func TestSetupTrialAsksThePromptOnce(t *testing.T) {
	if got := strings.Join(setupDeclaration().Trial("hi"), " "); got != "codex exec --skip-git-repo-check hi" {
		t.Fatalf("trial = %q", got)
	}
}
