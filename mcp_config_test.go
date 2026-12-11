package codex

import "testing"

func TestMCPConfigDecodesTheServersOfTheTOMLFile(t *testing.T) {
	content := "model = \"x\"\n[mcp_servers.docs]\ncommand = \"docs\"\nargs = [\"serve\"]\n[mcp_servers.docs.env]\nPIN = \"1\"\n[mcp_servers.web]\nurl = \"https://x.test\"\n"
	document, err := backendDeclaration().MCPConfig.Decode([]byte(content))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"mcpServers":{"docs":{"command":"docs","args":["serve"],"url":"","env":{"PIN":"1"}},"web":{"command":"","args":null,"url":"https://x.test","env":null}}}`
	if string(document) != want {
		t.Fatalf("Decode = %s, want %s", document, want)
	}
}

func TestMCPConfigRefusesContentThatIsNotTOML(t *testing.T) {
	if _, err := (mcpConfigFormat{}).Decode([]byte("[mcp_servers")); err == nil {
		t.Fatal("content that is not TOML was decoded")
	}
}
