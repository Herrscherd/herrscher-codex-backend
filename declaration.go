package codex

import contracts "github.com/Herrscherd/herrscher-contracts"

const (
	envCodexHome      = "CODEX_HOME"
	envGatewayBaseURL = "OPENAI_BASE_URL"
	envGatewayToken   = "CODEX_GATEWAY_TOKEN"
	codexDirName      = ".codex"
)

func backendDeclaration() *contracts.BackendDeclaration {
	return &contracts.BackendDeclaration{
		Login: contracts.LoginDeclaration{
			Command: []string{codexName, "login"},
			Form:    contracts.LoginBrowser,
		},
		Status: []string{codexName, "login", "status"},
		Home: contracts.HomeDeclaration{
			Env: envCodexHome,
			Dir: codexDirName,
		},
		Gateway: contracts.GatewayEnv{
			BaseURLEnv: envGatewayBaseURL,
			TokenEnv:   envGatewayToken,
		},
		Route: gatewayRoute{},
	}
}
