package codex

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"path"
	"strings"

	contracts "github.com/Herrscherd/herrscher-contracts"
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

type setupCatalog struct{}

func (setupCatalog) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	file, err := setupFiles.Open(path.Join("setup", name))
	if err != nil {
		return nil, fmt.Errorf("setup catalog: %w", err)
	}
	return file, nil
}

func setupDeclaration() *contracts.SetupDeclaration {
	return &contracts.SetupDeclaration{
		Module: "github.com/Herrscherd/herrscher-codex-backend",
		About:  setupKeyPrefix + "about",
		Order:  1,
		Trial:  func(prompt string) []string { return []string{codexName, "exec", "--skip-git-repo-check", prompt} },
		Screen: &contracts.SetupScreen{
			Title: setupKeyPrefix + "question",
			Modes: []contracts.SetupMode{
				{
					Form:  contracts.LoginBrowser,
					Label: setupKeyPrefix + "account",
					Hint:  setupKeyPrefix + "account_hint",
					Check: contracts.SetupCheck{Background: true, Run: checkSetupLogin},
				},
				{
					Form:   contracts.LoginKey,
					Fields: []contracts.SetupField{{Key: setupFieldKey, Hint: setupKeyPrefix + "key_hint", Secret: true}},
					Check:  contracts.SetupCheck{Reads: []string{setupFieldKey}, Run: signInWithSetupKey},
				},
			},
		},
	}
}

func checkSetupLogin(ctx context.Context, probe contracts.SetupProbe) contracts.SetupResult {
	out, err := probe.Command(ctx, "", codexName, setupLoginVerb, setupStatusVerb)
	if errors.Is(err, exec.ErrNotFound) {
		return contracts.SetupResult{State: contracts.SetupCommandMissing, Name: codexName}
	}
	status, _, _ := strings.Cut(string(out), "\n")
	account, loggedIn := strings.CutPrefix(strings.TrimSpace(status), setupLoggedIn)
	if err != nil || !loggedIn {
		return contracts.SetupResult{State: contracts.SetupSignedOut}
	}
	account = strings.TrimPrefix(strings.TrimSpace(account), setupUsing)
	account, _, _ = strings.Cut(account, setupMaskedKey)
	return contracts.SetupResult{State: contracts.SetupSignedIn, Name: account}
}

func signInWithSetupKey(ctx context.Context, probe contracts.SetupProbe) contracts.SetupResult {
	key := probe.Values[setupFieldKey]
	if strings.TrimSpace(key) == "" {
		return contracts.SetupResult{State: contracts.SetupKeyEmpty}
	}
	if _, err := probe.Command(ctx, key+"\n", codexName, setupLoginVerb, "--with-api-key"); errors.Is(err, exec.ErrNotFound) {
		return contracts.SetupResult{State: contracts.SetupCommandMissing, Name: codexName}
	}
	return checkSetupLogin(ctx, probe)
}
