package codex

import (
	"encoding/json"
	"strings"
	"testing"

	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/Herrscherd/herrscher-contracts/backend"
)

const (
	mcpTestCanonical = "mcp__herrscher-memory__recall"
	mcpTestSecret    = "sk-secret-argument"
)

func mcpItem(id, status, server, tool string, errorMessage any) map[string]any {
	item := map[string]any{
		fieldID:     id,
		fieldType:   "mcpToolCall",
		fieldServer: server,
		fieldTool:   tool,
		fieldStatus: status,
		"arguments": map[string]any{"token": mcpTestSecret},
		"result":    nil,
	}
	if errorMessage != nil {
		item[fieldError] = errorMessage
	}
	return item
}

func mcpError(message string) map[string]any {
	return map[string]any{fieldMessage: message}
}

func TestMCPStartCarriesTheCanonicalNameAndNoDetail(t *testing.T) {
	events := runToolTurn(
		t, turnScope{threadID: toolTestThread},
		toolTurnStarted(),
		toolItemNotice(methodItemStarted, mcpItem("mcp-1", "inProgress", "herrscher-memory", "recall", nil)),
		toolTurnCompleted(),
	)
	if got := kindsOf(events); !equalStrings(got, []string{backend.KindTool, eventResult}) {
		t.Fatalf("kinds = %v, want a tool start then the result", got)
	}
	start := events[0]
	if start.Tool != mcpTestCanonical || start.Detail != "" {
		t.Fatalf("start tool/detail = %q/%q, want %q/none", start.Tool, start.Detail, mcpTestCanonical)
	}
	call := mustToolCall(t, start)
	if call.ID != "mcp-1" || call.Tool != mcpTestCanonical || call.Detail != "" || call.Command != "" || call.State != contracts.ToolCallStarted {
		t.Fatalf("call = %+v, want the started call mcp-1 of the canonical name with no detail and no command", call)
	}
}

func TestMCPArgumentsNeverLeaveTheBackend(t *testing.T) {
	events := runToolTurn(
		t, turnScope{threadID: toolTestThread},
		toolTurnStarted(),
		toolItemNotice(methodItemStarted, mcpItem("mcp-2", "inProgress", "herrscher-memory", "recall", nil)),
		toolItemNotice(methodItemCompleted, mcpItem("mcp-2", "failed", "herrscher-memory", "recall", mcpError("denied by the server"))),
		toolTurnCompleted(),
	)
	for index := range events {
		encoded, err := json.Marshal(events[index])
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(encoded), mcpTestSecret) {
			t.Fatalf("event %q carries the arguments: %s", events[index].Kind, encoded)
		}
	}
}

func TestMCPSuccessfulCallEndsAsSucceededUnderTheSameName(t *testing.T) {
	events := runToolTurn(
		t, turnScope{threadID: toolTestThread},
		toolTurnStarted(),
		toolItemNotice(methodItemStarted, mcpItem("mcp-3", "inProgress", "herrscher-memory", "recall", nil)),
		toolItemNotice(methodItemCompleted, mcpItem("mcp-3", "completed", "herrscher-memory", "recall", nil)),
		toolTurnCompleted(),
	)
	if got := kindsOf(events); !equalStrings(got, []string{backend.KindTool, backend.KindToolDone, eventResult}) {
		t.Fatalf("kinds = %v, want one start, one finish and the result", got)
	}
	done := events[1]
	if done.Tool != "" || done.Detail != "" {
		t.Fatalf("finish carries tool %q and detail %q, want both empty", done.Tool, done.Detail)
	}
	call := mustToolCall(t, done)
	if call.ID != "mcp-3" || call.Tool != mcpTestCanonical || call.State != contracts.ToolCallSucceeded || call.Error != "" {
		t.Fatalf("call = %+v, want mcp-3 of the canonical name succeeded with no error", call)
	}
}

func TestMCPFailureReasonIsTheFirstLineOfItsMessage(t *testing.T) {
	tests := []struct {
		name    string
		message any
		want    string
	}{
		{name: "no error object", message: nil, want: reasonMCPFailed},
		{name: "empty message", message: mcpError(""), want: reasonMCPFailed},
		{name: "blank message", message: mcpError("   \t"), want: reasonMCPFailed},
		{name: "one line", message: mcpError("server unreachable"), want: "server unreachable"},
		{name: "several lines keep the first", message: mcpError("timeout after 30s\nstack: token " + mcpTestSecret), want: "timeout after 30s"},
		{name: "a leading blank line is skipped", message: mcpError("\n  no such tool"), want: "no such tool"},
		{name: "a long message is bounded", message: mcpError(strings.Repeat("e", 300)), want: strings.Repeat("e", 199) + "…"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			events := runToolTurn(
				t, turnScope{threadID: toolTestThread},
				toolTurnStarted(),
				toolItemNotice(methodItemStarted, mcpItem("mcp-4", "inProgress", "herrscher-memory", "recall", nil)),
				toolItemNotice(methodItemCompleted, mcpItem("mcp-4", "failed", "herrscher-memory", "recall", tt.message)),
				toolTurnCompleted(),
			)
			call := mustToolCall(t, events[len(events)-2])
			if call.ID != "mcp-4" || call.Tool != mcpTestCanonical || call.State != contracts.ToolCallFailed || call.Error != tt.want {
				t.Fatalf("call = %+v, want mcp-4 failed with error %q", call, tt.want)
			}
		})
	}
}

func TestMCPCallWithoutServerOrToolEmitsNothing(t *testing.T) {
	for name, start := range map[string]map[string]any{
		"no server": mcpItem("mcp-5", "inProgress", "", "recall", nil),
		"no tool":   mcpItem("mcp-5", "inProgress", "herrscher-memory", "", nil),
		"no fields": {fieldID: "mcp-5", fieldType: "mcpToolCall", fieldStatus: "inProgress"},
	} {
		t.Run(name, func(t *testing.T) {
			events := runToolTurn(
				t, turnScope{threadID: toolTestThread},
				toolTurnStarted(),
				toolItemNotice(methodItemStarted, start),
				toolItemNotice(methodItemCompleted, map[string]any{fieldID: "mcp-5", fieldType: "mcpToolCall", fieldStatus: "completed"}),
				toolTurnCompleted(),
			)
			if got := kindsOf(events); !equalStrings(got, []string{eventResult}) {
				t.Fatalf("kinds = %v, want the result alone", got)
			}
		})
	}
}

func TestMCPCallStillInProgressAtItsEndEmitsTheStartOnly(t *testing.T) {
	events := runToolTurn(
		t, turnScope{threadID: toolTestThread},
		toolTurnStarted(),
		toolItemNotice(methodItemStarted, mcpItem("mcp-6", "inProgress", "herrscher-memory", "recall", nil)),
		toolItemNotice(methodItemCompleted, mcpItem("mcp-6", "inProgress", "herrscher-memory", "recall", nil)),
		toolTurnCompleted(),
	)
	if got := kindsOf(events); !equalStrings(got, []string{backend.KindTool, eventResult}) {
		t.Fatalf("kinds = %v, want the start only before the result", got)
	}
}

func TestMCPFinishUsesTheNameOfItsStartWhenTheFinishNamesAnotherServer(t *testing.T) {
	events := runToolTurn(
		t, turnScope{threadID: toolTestThread},
		toolTurnStarted(),
		toolItemNotice(methodItemStarted, mcpItem("mcp-7", "inProgress", "herrscher-memory", "recall", nil)),
		toolItemNotice(methodItemCompleted, mcpItem("mcp-7", "completed", "", "", nil)),
		toolTurnCompleted(),
	)
	if call := mustToolCall(t, events[1]); call.Tool != mcpTestCanonical || call.State != contracts.ToolCallSucceeded {
		t.Fatalf("finish = %+v, want mcp-7 of the start name succeeded", call)
	}
}

func TestMCPItemKindIsRecognised(t *testing.T) {
	if got := parseItemKind("mcpToolCall"); got != itemMCPTool {
		t.Fatalf("parseItemKind = %v, want itemMCPTool", got)
	}
}

func TestCommandStillEndsUnderItsOwnName(t *testing.T) {
	events := runToolTurn(
		t, turnScope{threadID: toolTestThread},
		toolTurnStarted(),
		toolItemNotice(methodItemStarted, commandItem("call-cmd", "inProgress", "ls", nil)),
		toolItemNotice(methodItemCompleted, commandItem("call-cmd", "completed", "ls", 0)),
		toolTurnCompleted(),
	)
	if call := mustToolCall(t, events[1]); call.Tool != toolCommand || call.State != contracts.ToolCallSucceeded {
		t.Fatalf("finish = %+v, want the command call succeeded under %q", call, toolCommand)
	}
}
