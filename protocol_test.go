package codex

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

func recordedTurn(t *testing.T, name string) *bufio.Reader {
	t.Helper()
	recorded, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return bufio.NewReader(bytes.NewReader(recorded))
}

func asJSON(t *testing.T, events []contracts.BackendEvent) string {
	t.Helper()
	encoded, err := json.MarshalIndent(events, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

func TestRecordedTurnReportsItsCommandsAndItsAnswer(t *testing.T) {
	var events []contracts.BackendEvent
	onEvent := func(event contracts.BackendEvent) { events = append(events, event) }
	turn, err := readTurn(t.Context(), recordedTurn(t, "turn_completed.jsonl"), turnScope{threadID: "thread-1", requestID: 3}, onEvent, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if turn.Text != "done" || turn.IsError {
		t.Fatalf("turn = %+v, want the answer done without an error", turn)
	}
	const refused = "/usr/bin/zsh -lc 'touch probe.txt'"
	want := []contracts.BackendEvent{
		{Kind: contracts.BackendKindTool, Tool: toolCommand, Detail: "/usr/bin/zsh -lc false", ToolCall: &contracts.ToolCall{ID: "item-1", Tool: toolCommand, Detail: "/usr/bin/zsh -lc false", Command: "/usr/bin/zsh -lc false", State: contracts.ToolCallStarted}},
		{Kind: contracts.BackendKindToolDone, ToolCall: &contracts.ToolCall{ID: "item-1", Tool: toolCommand, State: contracts.ToolCallFailed, Error: "exit code 1"}},
		{Kind: contracts.BackendKindTool, Tool: toolCommand, Detail: refused, ToolCall: &contracts.ToolCall{ID: "item-2", Tool: toolCommand, Detail: refused, Command: refused, State: contracts.ToolCallStarted}},
		{Kind: contracts.BackendKindToolDone, ToolCall: &contracts.ToolCall{ID: "item-2", Tool: toolCommand, State: contracts.ToolCallFailed, Error: "exit code 1"}},
		{Kind: eventText, Detail: "done"},
		{Kind: eventResult},
	}
	if got, expected := asJSON(t, events), asJSON(t, want); got != expected {
		t.Fatalf("events = %s, want %s", got, expected)
	}
}

func TestRecordedFailureCarriesTheReasonOfCodex(t *testing.T) {
	turn, err := readTurn(t.Context(), recordedTurn(t, "turn_failed.jsonl"), turnScope{threadID: "thread-1", requestID: 3}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	const reason = "The 'gpt-5.5' model is not supported when using Codex with a ChatGPT account."
	if !turn.IsError || turn.ErrMsg != reason {
		t.Fatalf("turn = %+v, want a failure with the reason %q", turn, reason)
	}
}

func TestRecordedApprovalsAreAskedAndAnsweredOnTheirOwnID(t *testing.T) {
	var seen []contracts.ApprovalRequest
	var sent []approvalReply
	ctx := withAsker(t.Context(), answerWith(contracts.DecisionAllow, &seen))
	if _, err := readTurn(ctx, recordedTurn(t, "turn_approvals.jsonl"), turnScope{threadID: "thread-1", requestID: 3}, nil, nil, collectReplies(&sent)); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 2 {
		t.Fatalf("the asker saw %+v, want the file change then the command", seen)
	}
	if want := (contracts.ApprovalRequest{ID: "item/fileChange/requestApproval/0/thread-1/turn-1/item-1", Tool: toolWrite, Subject: "/work/note.txt"}); seen[0] != want {
		t.Fatalf("first request = %+v, want %+v", seen[0], want)
	}
	if want := (contracts.ApprovalRequest{ID: "item/commandExecution/requestApproval/1/thread-1/turn-1/item-2", Tool: toolBash, Subject: "/usr/bin/zsh -lc 'touch probe.txt'"}); seen[1] != want {
		t.Fatalf("second request = %+v, want %+v", seen[1], want)
	}
	if len(sent) != 2 || !sent[0].ID.matches(0) || !sent[1].ID.matches(1) {
		t.Fatalf("replies = %+v, want one on id 0 then one on id 1", sent)
	}
}

func TestAnApprovalIsAnsweredOnTheIDAsItArrived(t *testing.T) {
	for _, wire := range []string{"9007199254740993", "1.0", `"req-7"`} {
		message := parsedMessage(t, `{"id":`+wire+`,"method":"item/commandExecution/requestApproval","params":{}}`)
		reply, err := json.Marshal(approvalResponse(message.id, true))
		if err != nil {
			t.Fatal(err)
		}
		if want := `{"id":` + wire + `,"result":{"decision":"accept"}}`; string(reply) != want {
			t.Fatalf("reply = %s, want %s", reply, want)
		}
	}
}

func TestParseServerMessageReadsAFieldOfAnotherTypeAsAbsent(t *testing.T) {
	cases := []struct {
		name string
		line string
		want messageParams
	}{
		{
			name: "a command that is not a text",
			line: `{"params":{"threadId":"thread-1","command":["ls"]}}`,
			want: messageParams{threadID: "thread-1"},
		},
		{
			name: "a status that is an object",
			line: `{"params":{"threadId":"thread-1","turn":{"id":"turn-1","status":{"type":"idle"},"error":"boom"}}}`,
			want: messageParams{threadID: "thread-1", turnID: "turn-1", turn: turnState{id: "turn-1"}},
		},
		{
			name: "an item with one unusable field",
			line: `{"params":{"turnId":7,"willRetry":"yes","item":{"id":"item-1","type":"agent_message","text":"ok","command":{},"exitCode":"1"}}}`,
			want: messageParams{item: threadItem{id: "item-1", kind: itemAgentMessage, text: "ok"}},
		},
		{
			name: "a number no float holds",
			line: `{"id":1e400,"params":{"threadId":"thread-1","item":{"id":"item-1","type":"command_execution","exitCode":1e400}}}`,
			want: messageParams{threadID: "thread-1", item: threadItem{id: "item-1", kind: itemCommand}},
		},
		{
			name: "parameters that are a list",
			line: `{"params":["thread-1"]}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := fmt.Sprintf("%+v", parsedMessage(t, tc.line).params)
			if want := fmt.Sprintf("%+v", tc.want); got != want {
				t.Fatalf("params = %s, want %s", got, want)
			}
		})
	}
}

func TestParseServerMessageTellsARequestFromANoticeAndAReply(t *testing.T) {
	cases := []struct {
		name      string
		line      string
		isRequest bool
		rejection string
	}{
		{name: "a request", line: `{"id":9,"method":"item/tool/call"}`, isRequest: true},
		{name: "a request with a null id", line: `{"id":null,"method":"item/tool/call"}`, isRequest: true},
		{name: "a notice", line: `{"method":"turn/started"}`},
		{name: "a reply", line: `{"id":9,"result":{}}`},
		{name: "a reply with a null method", line: `{"id":9,"method":null,"result":{}}`},
		{name: "a rejection", line: `{"id":9,"error":{"message":"no"}}`, rejection: "no"},
		{name: "an error that is not an object", line: `{"id":9,"error":"no"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			message := parsedMessage(t, tc.line)
			if message.isRequest() != tc.isRequest {
				t.Fatalf("isRequest = %v, want %v", message.isRequest(), tc.isRequest)
			}
			if tc.rejection == "" {
				if message.rejection != nil {
					t.Fatalf("rejection = %+v, want none", message.rejection)
				}
				return
			}
			if message.rejection == nil || message.rejection.message != tc.rejection {
				t.Fatalf("rejection = %+v, want %q", message.rejection, tc.rejection)
			}
		})
	}
}

func TestAFileChangeNamesEveryPathItTouches(t *testing.T) {
	const line = `{"params":{"item":{"id":"item-1","type":"fileChange","changes":[{"path":"/work/old.go","kind":{"type":"update","move_path":"/work/new.go"}},{"path":"/work/gone.go","kind":{"type":"delete"}},{"path":"/work/kept.go","kind":{"type":"update","move_path":null}}]}}}`
	msg, err := parseServerMessage([]byte(line))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"/work/gone.go", "/work/kept.go", "/work/new.go", "/work/old.go"}
	if msg.params.item.kind != itemFileChange || !slices.Equal(msg.params.item.changedPaths, want) {
		t.Fatalf("item = %+v, want the paths %q", msg.params.item, want)
	}
}
