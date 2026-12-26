package codex

import (
	"testing"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

func registeredCodexPlugin(t *testing.T) contracts.Plugin {
	t.Helper()
	plugins := contracts.Default.Plugins()
	for index := range plugins {
		if plugins[index].Manifest.Kind == codexName {
			return plugins[index]
		}
	}
	t.Fatalf("the codex plugin is not registered")
	return contracts.Plugin{}
}

func TestCodexManifestDeclaresItsMakerAndAccess(t *testing.T) {
	manifest := registeredCodexPlugin(t).Manifest
	if manifest.Maker != "OpenAI" || manifest.Access != contracts.AccessBoth {
		t.Fatalf("maker %q, access %q; want OpenAI, both", manifest.Maker, manifest.Access)
	}
}

func TestCodexManifestAndCatalogPassTheContractChecks(t *testing.T) {
	plugin := registeredCodexPlugin(t)
	if err := contracts.ValidateManifestFacts(plugin.Manifest); err != nil {
		t.Fatalf("manifest refused: %v", err)
	}
	specs := specsFromCodex([]codexModel{{Model: "gpt-5.5", DisplayName: "GPT-5.5"}})
	if err := contracts.ValidateModelTexts(plugin.Catalog, specs); err != nil {
		t.Fatalf("model texts refused by the real catalog: %v", err)
	}
}

func TestCodexModelsCarryNoInventedText(t *testing.T) {
	specs := specsFromCodex([]codexModel{{Model: "gpt-5.5", DisplayName: "GPT-5.5"}, {Model: "gpt-5.5-codex-mini", DisplayName: "Mini"}})
	for index := range specs {
		spec := specs[index]
		if spec.Description != "" || spec.Role != "" {
			t.Fatalf("%s: description %q, role %q; want none", spec.ID, spec.Description, spec.Role)
		}
	}
}
