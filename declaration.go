package codex

import (
	"github.com/Herrscherd/herrscher-backend-kit/workspace"
	"github.com/Herrscherd/herrscher-contracts/backend"
)

const (
	envCodexHome      = "CODEX_HOME"
	envGatewayBaseURL = "OPENAI_BASE_URL"
	envGatewayToken   = "CODEX_GATEWAY_TOKEN"
	codexDirName      = ".codex"
	openAIProvider    = "openai"
	openAIPathSuffix  = "/v1"
	usageName         = "Codex"
	usageGlyph        = "◎"
	usageTone         = 0x8fb4ff
	usageOrder        = 1
	loginIssuer       = "ChatGPT"

	openAIBaseURL = "https://api.openai.com"
)

func backendDeclaration() *backend.Declaration {
	return &backend.Declaration{
		Login: backend.LoginDeclaration{
			Command: []string{codexName, "login"},
			Form:    backend.LoginBrowser,
			Issuer:  loginIssuer,
		},
		Status:  []string{codexName, "login", "status"},
		Install: []string{"npm", "install", "-g", "@openai/codex"},
		Home: backend.HomeDeclaration{
			Env: envCodexHome,
			Dir: codexDirName,
		},
		Gateway: backend.GatewayEnv{
			BaseURLEnv:    envGatewayBaseURL,
			TokenEnv:      envGatewayToken,
			Provider:      openAIProvider,
			BaseURLSuffix: openAIPathSuffix,
			Auth:          backend.GatewayAuthBearer,
		},
		Usage: backend.UsageDeclaration{
			Name:  usageName,
			Glyph: usageGlyph,
			Tone:  usageTone,
			Order: usageOrder,
		},
		Upstream: backend.UpstreamDeclaration{
			BaseURL: openAIBaseURL,
			Auth:    backend.GatewayAuthBearer,
		},
		MCPConfig:   mcpConfigFormat{},
		Route:       gatewayRoute{},
		Transcripts: transcriptFormat{},
		Workspace:   workspacePreparer{},
		Owned: backend.OwnedPaths{
			Worktree:    []string{workspaceConfigRelative, workspace.AgentsFile},
			Overwritten: []string{workspace.AgentsFile},
			IgnoredDirs: []string{codexDirName},
		},
		MCPFiles: backend.MCPFilesDeclaration{
			User:     workspaceConfigRelative,
			Worktree: workspaceConfigRelative,
			Section:  mcpServersTable,
		},
	}
}
