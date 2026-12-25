package codex

import (
	"log/slog"
	"strconv"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

const (
	reasonCommandFailed   = "command failed"
	reasonCommandDeclined = "command declined"
	maxOpenCalls          = 256
	maxSeenCalls          = 4096
	maxCallIDBytes        = 256
)

type callTracker struct {
	open      map[string]struct{}
	seen      map[string]struct{}
	openBound boundReport
	seenBound boundReport
}

type boundReport struct {
	name     string
	limit    int
	reported bool
}

func (t *callTracker) begin(callID string) bool {
	if len(callID) > maxCallIDBytes {
		return false
	}
	if _, known := t.seen[callID]; known {
		return false
	}
	if len(t.seen) >= maxSeenCalls {
		t.seenBound.warnOnce()
		return false
	}
	if t.seen == nil {
		t.open = make(map[string]struct{})
		t.seen = make(map[string]struct{})
		t.openBound = boundReport{name: "max_open", limit: maxOpenCalls}
		t.seenBound = boundReport{name: "max_seen", limit: maxSeenCalls}
	}
	t.seen[callID] = struct{}{}
	if len(t.open) >= maxOpenCalls {
		t.openBound.warnOnce()
		return false
	}
	t.open[callID] = struct{}{}
	return true
}

func (b *boundReport) warnOnce() {
	if b.reported {
		return
	}
	b.reported = true
	slog.Warn("tool calls reach a bound of the turn, later starts carry no lifecycle", "bound", b.name, "limit", b.limit)
}

func (t *callTracker) end(callID string) bool {
	if _, open := t.open[callID]; !open {
		return false
	}
	delete(t.open, callID)
	return true
}

func (c *turnCollector) startCommand(item threadItem) {
	if item.command == "" {
		return
	}
	c.emitToolStart(item, toolCommand, item.command)
}

func (c *turnCollector) finishCommand(item threadItem) {
	state, reason, finished := commandOutcome(item)
	if !finished {
		return
	}
	c.emitToolDone(item, toolCommand, state, reason)
}

func commandOutcome(item threadItem) (contracts.ToolCallState, string, bool) {
	exitReason, exited := nonZeroExit(item)
	switch item.status {
	case statusCompleted:
		if exited {
			return contracts.ToolCallFailed, exitReason, true
		}
		return contracts.ToolCallSucceeded, "", true
	case statusFailed:
		if exited {
			return contracts.ToolCallFailed, exitReason, true
		}
		return contracts.ToolCallFailed, reasonCommandFailed, true
	case statusDeclined:
		return contracts.ToolCallFailed, reasonCommandDeclined, true
	}
	return 0, "", false
}

func nonZeroExit(item threadItem) (string, bool) {
	if item.exitCode == 0 {
		return "", false
	}
	return "exit code " + strconv.Itoa(item.exitCode), true
}

func (c *turnCollector) emitToolStart(item threadItem, tool, detail string) {
	event := contracts.BackendEvent{Kind: contracts.BackendKindTool, Tool: tool, Detail: detail}
	if item.id != "" && c.calls.begin(item.id) {
		event.ToolCall = &contracts.ToolCall{ID: item.id, Tool: tool, Detail: detail, State: contracts.ToolCallStarted}
	}
	c.emit(event)
}

func (c *turnCollector) emitToolDone(item threadItem, tool string, state contracts.ToolCallState, reason string) {
	if item.id == "" || !c.calls.end(item.id) {
		return
	}
	c.emit(contracts.BackendEvent{
		Kind:     contracts.BackendKindToolDone,
		ToolCall: &contracts.ToolCall{ID: item.id, Tool: tool, State: state, Error: reason},
	})
}
