package codex

import (
	"github.com/Herrscherd/herrscher-backend-kit/workspace"
	contracts "github.com/Herrscherd/herrscher-contracts"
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

func backendDeclaration() *contracts.BackendDeclaration {
	return &contracts.BackendDeclaration{
		Login: contracts.LoginDeclaration{
			Command: []string{codexName, "login"},
			Form:    contracts.LoginBrowser,
			Issuer:  loginIssuer,
		},
		Status:  []string{codexName, "login", "status"},
		Install: []string{"npm", "install", "-g", "@openai/codex"},
		Home: contracts.HomeDeclaration{
			Env: envCodexHome,
			Dir: codexDirName,
		},
		Gateway: contracts.GatewayEnv{
			BaseURLEnv:    envGatewayBaseURL,
			TokenEnv:      envGatewayToken,
			Provider:      openAIProvider,
			BaseURLSuffix: openAIPathSuffix,
			Auth:          contracts.GatewayAuthBearer,
		},
		Usage: contracts.UsageDeclaration{
			Name:  usageName,
			Glyph: usageGlyph,
			Tone:  usageTone,
			Order: usageOrder,
		},
		Upstream: contracts.UpstreamDeclaration{
			BaseURL: openAIBaseURL,
			Auth:    contracts.GatewayAuthBearer,
		},
		MCPConfig:   mcpConfigFormat{},
		Route:       gatewayRoute{},
		Transcripts: transcriptFormat{},
		Workspace:   workspacePreparer{},
		Owned: contracts.OwnedPaths{
			Worktree:    []string{workspaceConfigRelative, workspace.AgentsFile},
			Overwritten: []string{workspace.AgentsFile},
			IgnoredDirs: []string{codexDirName},
		},
	}
}
