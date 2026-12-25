package codex

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

const (
	execLeavesChild   = "exec-leaves-child"
	execWaitsForChild = "exec-waits-for-child"
	processLimit      = 30 * time.Second
)

func fakeCodexHeartbeat(t *testing.T) string {
	t.Helper()
	heartbeat := filepath.Join(t.TempDir(), "heartbeat")
	t.Setenv(fakeHeartbeatEnv, heartbeat)
	return heartbeat
}

func TestTheEndOfASessionKillsWhatItsServerStarted(t *testing.T) {
	heartbeat := fakeCodexHeartbeat(t)
	command := fakeCodexCommand(t, "session")
	ctx, cancel := context.WithTimeout(t.Context(), processLimit)
	defer cancel()
	session, err := startAppSession(ctx, ctx, []string{command}, "", "", t.TempDir(), false, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if session.threadID != "thread-1" {
		t.Fatalf("thread = %q, want the one of the response", session.threadID)
	}
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
	requireHeartbeatStopped(t, heartbeat)
}

func TestACanceledExecKillsWhatItStarted(t *testing.T) {
	heartbeat := fakeCodexHeartbeat(t)
	command := fakeCodexCommand(t, execWaitsForChild)
	ctx, cancel := context.WithTimeout(t.Context(), processLimit)
	defer cancel()
	canceled := make(chan struct{})
	go func() {
		defer close(canceled)
		waitForHeartbeat(ctx, heartbeat)
		cancel()
	}()
	text, err := runCmd(ctx, command, "", "", t.TempDir(), false, nil, contracts.Prompt{Content: "hi"})
	cancel()
	<-canceled
	if err == nil {
		t.Fatal("a canceled exec succeeded")
	}
	if text != "done" {
		t.Fatalf("text = %q, want what the exec printed before its end", text)
	}
	requireHeartbeatStopped(t, heartbeat)
}
