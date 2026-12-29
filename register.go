package codex

import (
	"context"

	"github.com/Herrscherd/herrscher-backend-kit/assets"
	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/Herrscherd/herrscher-contracts/backend"
	"github.com/Herrscherd/herrscher-contracts/plugin"
)

func init() {
	plugin.Register(plugin.Plugin{
		Manifest: contracts.Manifest{
			Kind:        codexName,
			DisplayName: "Codex",
			Logo:        "codex",
			Category:    contracts.CategoryBackend,
			Status:      contracts.StatusLive,
			Maker:       "OpenAI",
			Access:      contracts.AccessBoth,
			Config: []contracts.Setting{
				{Key: "cmd", Env: "CODEX_CMD", Help: "base command to run the agent", Default: codexName},
				{Key: "model", Env: "CODEX_MODEL", Help: "model override"},
				{Key: "effort", Env: "CODEX_EFFORT", Help: "reasoning effort override"},
				{Key: kindStream, Env: "CODEX_STREAM", Help: "persistent app-server mode (false to disable)", Default: "true"},
				{Key: "dir", Env: "CODEX_DIR", Help: "working directory"},
				{Key: "compactTimeout", Env: envCompactTimeout, Help: "deadline of one compaction, a Go duration such as 15m (default 10m)"},
				{Key: "kind", Env: "CODEX_KIND", Help: "backend kind"},
				{Key: "env", Env: "", Help: "per-session env injected at spawn (K=V per line); host-supplied, never from the environment"},
			},
			Capabilities: contracts.Capabilities{Gate: contracts.GrainTool, Compactor: true},
		},
		Declaration: backendDeclaration(),
		Setup:       setupDeclaration(),
		Catalog:     assets.Folder{Files: setupFiles, Name: "setup"},
		UI:          assets.Folder{Files: uiFiles, Name: "ui"},
		Discover:    discover,
		Probe:       probe,
		Limits:      readLimits,
		Backend: func(ctx context.Context, cfg contracts.PluginConfig) (backend.Backend, error) {
			compactTimeout, err := parseCompactTimeout(cfg.Get("compactTimeout"))
			if err != nil {
				return nil, err
			}
			return NewBackend(ctx, Config{
				Kind:           cfg.Get("kind"),
				Stream:         cfg.Get("stream") != "false",
				Cmd:            cfg.Get("cmd"),
				Model:          cfg.Get("model"),
				Effort:         cfg.Get("effort"),
				Dir:            cfg.Get("dir"),
				ResumeID:       cfg.Get("resume"),
				Env:            backend.ParseEnvSetting(cfg.Get("env")),
				CompactTimeout: compactTimeout,
			})
		},
	})
}
