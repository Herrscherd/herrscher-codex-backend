package codex

import (
	"strconv"

	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/Herrscherd/herrscher-contracts/backend"
)

const (
	reasonCommandFailed   = "command failed"
	reasonCommandDeclined = "command declined"
)

func (c *turnCollector) startCommand(item threadItem) {
	if item.command == "" {
		return
	}
	c.emitToolStart(item, toolCommand, item.command, item.command)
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

func (c *turnCollector) emitToolStart(item threadItem, tool, detail, command string) {
	event := backend.Event{Kind: backend.KindTool, Tool: tool, Detail: detail}
	if c.calls.Begin(item.id, tool) {
		event.ToolCall = &contracts.ToolCall{ID: item.id, Tool: tool, Detail: detail, Command: command, State: contracts.ToolCallStarted}
	}
	c.emit(event)
}

func (c *turnCollector) emitToolDone(item threadItem, tool string, state contracts.ToolCallState, reason string) {
	if _, isOpen := c.calls.Finish(item.id); !isOpen {
		return
	}
	c.emit(backend.Event{
		Kind:     backend.KindToolDone,
		ToolCall: &contracts.ToolCall{ID: item.id, Tool: tool, State: state, Error: reason},
	})
}
