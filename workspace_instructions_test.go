package codex

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/Herrscherd/herrscher-backend-kit/workspace"
	contracts "github.com/Herrscherd/herrscher-contracts"
)

func TestWorkspaceWritesNoAgentsFileWithoutInstructions(t *testing.T) {
	dir := prepareWorkspaceIn(t, contracts.Workspace{})
	if _, err := os.Stat(filepath.Join(dir, workspace.AgentsFile)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("%s written for a workspace without instructions: %v", workspace.AgentsFile, err)
	}
}
