package codex

import (
	"encoding/json"

	"github.com/BurntSushi/toml"
)

const mcpConfigExtension = ".toml"

type mcpConfigFormat struct{}

type mcpConfig struct {
	Servers map[string]mcpConfigServer `json:"mcpServers" toml:"mcp_servers"`
}

type mcpConfigServer struct {
	Command string            `json:"command" toml:"command"`
	Args    []string          `json:"args" toml:"args"`
	URL     string            `json:"url" toml:"url"`
	Env     map[string]string `json:"env" toml:"env"`
}

func (mcpConfigFormat) Extension() string {
	return mcpConfigExtension
}

func (mcpConfigFormat) Decode(content []byte) ([]byte, error) {
	var config mcpConfig
	if err := toml.Unmarshal(content, &config); err != nil {
		return nil, err
	}
	return json.Marshal(config)
}
