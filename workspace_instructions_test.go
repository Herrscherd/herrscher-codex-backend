package codex

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

func TestWorkspaceWritesNoAgentsFileWithoutInstructions(t *testing.T) {
	dir := prepareWorkspaceIn(t, contracts.Workspace{})
	if _, err := os.Stat(filepath.Join(dir, workspaceAgentsRelative)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("%s written for a workspace without instructions: %v", workspaceAgentsRelative, err)
	}
}
