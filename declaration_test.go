package codex

import (
	"context"
	"strings"
	"testing"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

func TestBackendDeclarationIsValid(t *testing.T) {
	if err := backendDeclaration().Validate(); err != nil {
		t.Fatalf("declaration does not validate: %v", err)
	}
}

func TestDeclarationNamesTheChatGPTLoginIssuer(t *testing.T) {
	if got := backendDeclaration().Login.Issuer; got != "ChatGPT" {
		t.Fatalf("Login.Issuer = %q, want ChatGPT", got)
	}
}

func TestGatewayRoutePointsHomeAndTokenAtTheSession(t *testing.T) {
	preparation, err := gatewayRoute{}.PrepareGateway(context.Background(), contracts.GatewayRoute{
		BaseURL:    "https://gw.example/openai",
		Token:      "session-token",
		SessionDir: "/sessions/one",
	})
	if err != nil {
		t.Fatalf("PrepareGateway: %v", err)
	}
	if got := preparation.Env[envCodexHome]; got != "/sessions/one" {
		t.Fatalf("%s = %q, want the session directory", envCodexHome, got)
	}
	if got := preparation.Env[envGatewayToken]; got != "session-token" {
		t.Fatalf("%s = %q, want the session token", envGatewayToken, got)
	}
	if config := preparation.Files[configFileName]; !strings.Contains(config, `base_url = "https://gw.example/openai"`) {
		t.Fatalf("config.toml lacks the gateway base URL:\n%s", config)
	}
}

func TestDeclarationRoutesProviderKeysThroughTheOpenAIPool(t *testing.T) {
	gateway := backendDeclaration().Gateway
	if gateway.Provider != openAIProvider || gateway.BaseURLSuffix != openAIPathSuffix || gateway.Auth != contracts.GatewayAuthBearer {
		t.Fatalf("gateway = %+v, want the openai pool under %s with bearer auth", gateway, openAIPathSuffix)
	}
	if usage := backendDeclaration().Usage; usage.Name != usageName || usage.Tone != usageTone {
		t.Fatalf("usage = %+v, want %s", usage, usageName)
	}
}
