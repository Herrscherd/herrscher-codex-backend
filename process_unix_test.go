//go:build unix

package codex

import (
	"context"
	"io"
	"testing"

	"github.com/Herrscherd/herrscher-backend-kit/child"
	contracts "github.com/Herrscherd/herrscher-contracts"
)

func TestAFinishedExecKillsWhatItLeft(t *testing.T) {
	heartbeat := fakeCodexHeartbeat(t)
	command := fakeCodexCommand(t, execLeavesChild)
	ctx, cancel := context.WithTimeout(t.Context(), processLimit)
	defer cancel()
	text, err := runCmd(ctx, command, "", "", t.TempDir(), false, nil, contracts.Prompt{Content: "hi"})
	if err != nil || text != "done" {
		t.Fatalf("text = %q, err = %v, want the answer and no error", text, err)
	}
	requireHeartbeatStopped(t, heartbeat)
}

func TestStopProcessIgnoresAnEscapedChildThatHoldsTheErrors(t *testing.T) {
	cmd := child.Command{Argv: []string{"sh", "-c", "setsid sleep 5 > /dev/null & sleep 0.2"}}.Cmd(t.Context())
	cmd.Stderr = &boundedBuffer{limit: stderrCaptureLimit}
	cmd.WaitDelay = appServerWaitDelay
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadAll(stdout); err != nil {
		t.Fatal(err)
	}
	session := &appSession{cmd: cmd}
	if err := session.stopProcess(); err != nil {
		t.Fatalf("stopProcess = %v, want nil once the server is gone", err)
	}
}
