package codex

import (
	contracts "github.com/Herrscherd/herrscher-contracts"
)

const reasonMCPFailed = "tool call failed"

func (c *turnCollector) startMCPTool(item threadItem) {
	name := mcpToolName(item.server, item.tool)
	if name == "" {
		return
	}
	c.emitToolStart(item, name, "", "")
}

func (c *turnCollector) finishMCPTool(item threadItem) {
	state, reason, finished := mcpToolOutcome(item)
	if !finished {
		return
	}
	c.emitToolDone(item, state, reason)
}

func mcpToolName(server, tool string) string {
	if server == "" || tool == "" {
		return ""
	}
	return mcpPrefix + server + "__" + tool
}

func mcpToolOutcome(item threadItem) (contracts.ToolCallState, string, bool) {
	switch item.status {
	case statusCompleted:
		return contracts.ToolCallSucceeded, "", true
	case statusFailed:
		return contracts.ToolCallFailed, orDefault(noticeReason(item.errorMessage), reasonMCPFailed), true
	}
	return 0, "", false
}

func orDefault(text, fallback string) string {
	if text == "" {
		return fallback
	}
	return text
}
