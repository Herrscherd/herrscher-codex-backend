package codex

import (
	"slices"
	"testing"
)

func TestDeclarationInstallIsTheOfficialNpmCommand(t *testing.T) {
	want := []string{"npm", "install", "-g", "@openai/codex"}
	if got := backendDeclaration().Install; !slices.Equal(got, want) {
		t.Fatalf("Install = %v, want %v", got, want)
	}
}
