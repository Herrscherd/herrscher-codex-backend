package codex

import (
	"context"
	"strings"
	"testing"

	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/Herrscherd/herrscher-contracts/backend"
	"github.com/Herrscherd/herrscher-contracts/plugin"
)

func backendPlugin(t *testing.T) plugin.Plugin {
	t.Helper()
	backends := plugin.Default.Backends()
	for i := range backends {
		if backends[i].Manifest.Kind == "codex" {
			return backends[i]
		}
	}
	t.Fatal("codex backend did not self-register")
	return plugin.Plugin{}
}

func envSetting(t *testing.T) contracts.Setting {
	t.Helper()
	declared := backendPlugin(t)
	for index := range declared.Manifest.Config {
		if declared.Manifest.Config[index].Key == "env" {
			return declared.Manifest.Config[index]
		}
	}
	t.Fatal(`the manifest declares no "env" setting: the host cannot inject gateway credentials`)
	return contracts.Setting{}
}

func TestFactoryCarriesEnvSettingToTheChild(t *testing.T) {
	p := backendPlugin(t)
	if p.Backend == nil {
		t.Fatal("Codex backend factory is nil")
	}
	setting := backend.EncodeEnvSetting(map[string]string{"HERRSCHER_ENV_PROBE": "injected"})

	b, err := p.Backend(context.Background(), contracts.PluginConfig{Settings: map[string]string{
		"kind": "oneshot",
		"cmd":  writeEnvProbeScript(t),
		"env":  setting,
	}})
	if err != nil {
		t.Fatalf("factory: %v", err)
	}
	out, err := b.Respond(context.Background(), contracts.Prompt{Content: "x"}, nil)
	if err != nil {
		t.Fatalf("Respond: %v (output %q)", err, out)
	}
	if !strings.Contains(out, "HERRSCHER_ENV_PROBE=injected") {
		t.Fatalf(`the "env" setting never reached the child environment:\n%s`, out)
	}
}

func TestEnvSettingIsNotEnvBound(t *testing.T) {
	s := envSetting(t)
	if s.Env != "" {
		t.Errorf(`the "env" setting is bound to %q; it must never be readable from the daemon environment`, s.Env)
	}
	if s.Default != "" {
		t.Errorf(`the "env" setting has default %q; a default would inject environment into every session`, s.Default)
	}
}

func TestSelfRegisteredAsBackend(t *testing.T) {
	for _, p := range plugin.Default.Backends() {
		if p.Manifest.Kind == "codex" {
			if p.Backend == nil {
				t.Fatal("Codex backend factory is nil")
			}
			return
		}
	}
	t.Fatal("Codex backend did not self-register")
}

func TestManifestDeclaresDisplayIdentity(t *testing.T) {
	for _, p := range plugin.Default.Backends() {
		if p.Manifest.Kind != "codex" {
			continue
		}
		if p.Manifest.DisplayName != "Codex" || p.Manifest.Logo != "codex" {
			t.Fatalf("display identity = %q/%q, want Codex/codex", p.Manifest.DisplayName, p.Manifest.Logo)
		}
		return
	}
	t.Fatal("codex did not self-register into plugin.Default")
}
