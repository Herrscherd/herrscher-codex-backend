package codex

import (
	"bufio"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/Herrscherd/herrscher-contracts/backend"
)

func TestReadExecAnswer(t *testing.T) {
	cases := []struct {
		name   string
		output string
		want   string
	}{
		{
			name: "the message between two events",
			output: `{"type":"thread.started","thread_id":"t"}` + "\n" +
				`{"type":"item.completed","item":{"type":"agent_message","text":"final answer"}}` + "\n" +
				`{"type":"turn.completed"}` + "\n",
			want: "final answer",
		},
		{
			name:   "the camel case item type",
			output: `{"type":"item.completed","item":{"type":"agentMessage","text":"actual answer"}}` + "\n",
			want:   "actual answer",
		},
		{
			name: "the last of two messages",
			output: `{"type":"item.completed","item":{"type":"agent_message","text":"first"}}` + "\n" +
				`{"type":"item.completed","item":{"type":"agent_message","text":"second"}}` + "\n" +
				`{"type":"item.completed","item":{"type":"agent_message","text":""}}` + "\n",
			want: "second",
		},
		{
			name: "a footer after the message",
			output: `{"type":"item.completed","item":{"type":"agent_message","text":"final answer"}}` + "\n" +
				"tokens used: 12043\n",
			want: "final answer",
		},
		{name: "the last plain line without a message", output: "warming up\ntokens used: 12043\r\n\n", want: "tokens used: 12043"},
		{name: "a last line without a line feed", output: `{"item":{"type":"agent_message","text":"cut"}}`, want: "cut"},
		{name: "events only", output: `{"type":"turn.completed"}` + "\n", want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := readExecAnswer(strings.NewReader(tc.output))
			if err != nil || got != tc.want {
				t.Fatalf("readExecAnswer = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestRunCmdStopsACommandWhoseLineNeverEnds(t *testing.T) {
	fake := filepath.Join(t.TempDir(), "codex")
	script := "#!/bin/sh\n" +
		`echo '{"item":{"type":"agent_message","text":"hidden"}}'` + "\n" +
		"exec tr '\\0' x </dev/zero\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := runCmd(t.Context(), fake, "", "", "", false, nil, contracts.Prompt{Content: "unused"})
	if !errors.Is(err, errLineTooLong) {
		t.Fatalf("err = %v, want errLineTooLong", err)
	}
	if _, killed := errors.AsType[*exec.ExitError](err); killed {
		t.Fatalf("err = %v, want no exit status: the backend stopped the command itself", err)
	}
	if got != "" {
		t.Fatalf("answer = %q, want none: a caller that has a text shows it instead of the error", got)
	}
}

func TestTheHandshakeRefusesALineThatIsTooLong(t *testing.T) {
	session := &appSession{out: bufio.NewReader(strings.NewReader(strings.Repeat("x", maxLineBytes+1)))}
	if _, err := session.waitResponse(1); !errors.Is(err, errLineTooLong) {
		t.Fatalf("err = %v, want errLineTooLong", err)
	}
}

func TestReadTurnNeverReplaysATurnWhoseFirstLineIsTooLong(t *testing.T) {
	reader := bufio.NewReader(strings.NewReader(strings.Repeat("x", maxLineBytes+1)))
	_, err := readTurn(context.Background(), reader, turnScope{}, nil, nil, nil)
	if !errors.Is(err, errLineTooLong) {
		t.Fatalf("err = %v, want errLineTooLong", err)
	}
	if restartable(err) {
		t.Fatalf("err = %v would run the turn again", err)
	}
}

func TestRespondDropsTheSessionThatWroteALineTooLong(t *testing.T) {
	peer := newCompactPeer(t, func(request map[string]any) []map[string]any {
		if request[fieldMethod] != "turn/start" {
			return nil
		}
		return []map[string]any{turnStartedNotice("turn-1"), agentText("turn-1", strings.Repeat("x", maxLineBytes))}
	})
	r := compactingResponder(peer)
	if _, err := respondWithin(t, r, "un"); !errors.Is(err, errLineTooLong) {
		t.Fatalf("err = %v, want errLineTooLong", err)
	}
	if r.sess != nil {
		t.Fatal("the session left in the middle of a line was kept")
	}
}

func TestCompactDropsTheSessionThatWroteALineTooLong(t *testing.T) {
	peer := newCompactPeer(t, answerCompaction(agentText("turn-1", strings.Repeat("x", maxLineBytes))))
	r := compactingResponder(peer)
	if _, err := r.Compact(t.Context(), backend.CompactRequest{}, nil); !errors.Is(err, errLineTooLong) {
		t.Fatalf("err = %v, want errLineTooLong", err)
	}
	if r.sess != nil {
		t.Fatal("the session left in the middle of a line was kept")
	}
}
