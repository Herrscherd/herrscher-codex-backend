package codex

import (
	"testing"

	"github.com/Herrscherd/herrscher-backend-kit/assets"
	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/Herrscherd/herrscher-contracts/plugin"
)

func TestUIFolderDeclaresTheBrand(t *testing.T) {
	declared := &plugin.Plugin{Manifest: contracts.Manifest{Kind: codexName}, UI: assets.Folder{Files: uiFiles, Name: "ui"}}
	if err := plugin.ValidateUI(declared); err != nil {
		t.Fatalf("ValidateUI = %v, want nil", err)
	}
	bundle, err := plugin.LoadUI(declared)
	if err != nil {
		t.Fatalf("LoadUI = %v, want nil", err)
	}
	if bundle.Declaration.Brand != "brand.svg" || bundle.Icons["brand.svg"] == "" {
		t.Fatalf("LoadUI = %+v, want the brand.svg mark", bundle)
	}
}
