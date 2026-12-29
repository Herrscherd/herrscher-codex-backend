package codex

import (
	"context"
	"embed"
	"errors"
	"os/exec"
	"strings"

	"github.com/Herrscherd/herrscher-contracts/backend"
	"github.com/Herrscherd/herrscher-contracts/plugin"
)

const (
	setupFieldKey   = "key"
	setupKeyPrefix  = "codex.setup."
	setupLoggedIn   = "Logged in"
	setupUsing      = "using "
	setupMaskedKey  = " - "
	setupLoginVerb  = "login"
	setupStatusVerb = "status"
)

//go:embed setup
var setupFiles embed.FS

func setupDeclaration() *plugin.SetupDeclaration {
	return &plugin.SetupDeclaration{
		Module: "github.com/Herrscherd/herrscher-codex-backend",
		About:  setupKeyPrefix + "about",
		Order:  1,
		Trial:  func(prompt string) []string { return []string{codexName, "exec", "--skip-git-repo-check", prompt} },
		Screen: &plugin.SetupScreen{
			Title: setupKeyPrefix + "question",
			Modes: []plugin.SetupMode{
				{
					Form:  backend.LoginBrowser,
					Label: setupKeyPrefix + "account",
					Hint:  setupKeyPrefix + "account_hint",
					Check: plugin.SetupCheck{Background: true, Run: checkSetupLogin},
				},
				{
					Form:   backend.LoginKey,
					Fields: []plugin.SetupField{{Key: setupFieldKey, Hint: setupKeyPrefix + "key_hint", Secret: true}},
					Check:  plugin.SetupCheck{Reads: []string{setupFieldKey}, Run: signInWithSetupKey},
				},
			},
		},
	}
}

func checkSetupLogin(ctx context.Context, probe plugin.SetupProbe) plugin.SetupResult {
	out, err := probe.Command(ctx, "", codexName, setupLoginVerb, setupStatusVerb)
	if errors.Is(err, exec.ErrNotFound) {
		return plugin.SetupResult{State: plugin.SetupCommandMissing, Name: codexName}
	}
	status, _, _ := strings.Cut(string(out), "\n")
	account, loggedIn := strings.CutPrefix(strings.TrimSpace(status), setupLoggedIn)
	if err != nil || !loggedIn {
		return plugin.SetupResult{State: plugin.SetupSignedOut}
	}
	account = strings.TrimPrefix(strings.TrimSpace(account), setupUsing)
	account, _, _ = strings.Cut(account, setupMaskedKey)
	return plugin.SetupResult{State: plugin.SetupSignedIn, Name: account}
}

func signInWithSetupKey(ctx context.Context, probe plugin.SetupProbe) plugin.SetupResult {
	key := probe.Values[setupFieldKey]
	if strings.TrimSpace(key) == "" {
		return plugin.SetupResult{State: plugin.SetupKeyEmpty}
	}
	if _, err := probe.Command(ctx, key+"\n", codexName, setupLoginVerb, "--with-api-key"); errors.Is(err, exec.ErrNotFound) {
		return plugin.SetupResult{State: plugin.SetupCommandMissing, Name: codexName}
	}
	return checkSetupLogin(ctx, probe)
}
