package codex

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/Herrscherd/herrscher-backend-kit/toolcall"
	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/Herrscherd/herrscher-contracts/backend"
)

type turnScope struct {
	threadID   string
	requestID  int
	compaction bool
}

const (
	maxParkedCompletions = 16
	maxParkedRequests    = 16
)

type turnCollector struct {
	scope          turnScope
	onEvent        func(backend.Event)
	warner         *approver
	turnID         string
	parked         []turnState
	parkedRequests []serverMessage
	result         turnResult
	deltas         strings.Builder
	observed       bool
	calls          toolcall.Tracker
	pathsByItem    map[string][]string
}

func readTurn(ctx context.Context, reader *bufio.Reader, scope turnScope, onEvent func(backend.Event), approvals *approver, respondHoldingSendLock func(approvalReply) error) (turnResult, error) {
	approvals = approvalsForTurn(ctx, approvals)
	collector := &turnCollector{scope: scope, onEvent: onEvent, warner: warnerFor(approvals), pathsByItem: make(map[string][]string)}
	result, err := collector.read(ctx, reader, approvals, respondHoldingSendLock)
	if declined := collector.declineParkedRequests(respondHoldingSendLock); declined != nil {
		err = errors.Join(err, declined)
	}
	return result, err
}

func (c *turnCollector) read(ctx context.Context, reader *bufio.Reader, approvals *approver, respondHoldingSendLock func(approvalReply) error) (turnResult, error) {
	for {
		line, err := readLine(reader)
		if len(line) > 0 {
			result, done, handleErr := c.consumeLine(ctx, line, approvals, respondHoldingSendLock)
			if done || handleErr != nil {
				return result, handleErr
			}
		}
		if err != nil {
			return c.readFailure(err)
		}
	}
}

func (c *turnCollector) consumeLine(ctx context.Context, line []byte, approvals *approver, respondHoldingSendLock func(approvalReply) error) (turnResult, bool, error) {
	msg, err := parseServerMessage(line)
	if err != nil {
		slog.Debug("skipping a line from codex that is not a JSON object", "error", err)
		return turnResult{}, false, nil
	}
	c.observed = true
	if msg.rejection != nil {
		return c.reject(msg.rejection.message), true, nil
	}
	if err := c.adoptTurnResponse(msg); err != nil {
		return turnResult{}, true, err
	}
	if err := c.serveParkedRequests(ctx, approvals, respondHoldingSendLock); err != nil {
		return turnResult{}, true, err
	}
	if c.result.completed {
		return c.outcome(), true, nil
	}
	if msg.isRequest() {
		return turnResult{}, false, c.answerRequest(ctx, msg, approvals, respondHoldingSendLock)
	}
	if err := c.handleNotification(msg); err != nil {
		return turnResult{}, true, err
	}
	if err := c.serveParkedRequests(ctx, approvals, respondHoldingSendLock); err != nil {
		return turnResult{}, true, err
	}
	if c.result.completed {
		return c.outcome(), true, nil
	}
	return turnResult{}, false, nil
}

func (c *turnCollector) answerRequest(ctx context.Context, msg serverMessage, approvals *approver, respondHoldingSendLock func(approvalReply) error) error {
	if c.scope.threadID != "" {
		if threadID := msg.params.threadID; threadID != c.scope.threadID {
			slog.Error("approval declined: the request names another thread", "method", msg.method, "expected", c.scope.threadID, "got", threadID)
			return respondHoldingSendLock(approvalResponse(msg.id, false))
		}
	}
	turn := msg.params.turnID
	if turn == "" && looksLikeApprovalRequest(msg.method) {
		c.warner.warnDeclined(causeNoTurnID, msg.method)
		return respondHoldingSendLock(approvalResponse(msg.id, false))
	}
	if turn != "" && c.turnID == "" {
		return c.parkRequest(msg, respondHoldingSendLock)
	}
	if turn != "" && turn != c.turnID {
		slog.Error("approval declined: the request names another turn", "method", msg.method, "expected", c.turnID, "got", turn)
		return respondHoldingSendLock(approvalResponse(msg.id, false))
	}
	msg.params.changedPaths = mergePaths(msg.params.changedPaths, c.pathsByItem[msg.params.itemID])
	return answerApproval(ctx, msg, approvals, respondHoldingSendLock)
}

func (c *turnCollector) parkRequest(msg serverMessage, respondHoldingSendLock func(approvalReply) error) error {
	if len(c.parkedRequests) == maxParkedRequests {
		slog.Error("approval declined: too many requests arrived before the turn id was known", "method", msg.method, "limit", maxParkedRequests)
		return respondHoldingSendLock(approvalResponse(msg.id, false))
	}
	c.parkedRequests = append(c.parkedRequests, msg)
	return nil
}

func (c *turnCollector) serveParkedRequests(ctx context.Context, approvals *approver, respondHoldingSendLock func(approvalReply) error) error {
	if c.turnID == "" {
		return nil
	}
	for len(c.parkedRequests) > 0 {
		msg := c.parkedRequests[0]
		c.parkedRequests = c.parkedRequests[1:]
		if err := c.answerRequest(ctx, msg, approvals, respondHoldingSendLock); err != nil {
			return err
		}
	}
	return nil
}

func (c *turnCollector) declineParkedRequests(respondHoldingSendLock func(approvalReply) error) error {
	var errs []error
	for index := range c.parkedRequests {
		parked := &c.parkedRequests[index]
		slog.Error("approval declined: the turn ended with the request unanswered", "method", parked.method)
		errs = append(errs, respondHoldingSendLock(approvalResponse(parked.id, false)))
	}
	c.parkedRequests = nil
	return errors.Join(errs...)
}

func (c *turnCollector) adoptTurnResponse(msg serverMessage) error {
	if c.scope.requestID == 0 || !msg.answers(c.scope.requestID) {
		return nil
	}
	return c.learnTurnID(msg.resultTurnID)
}

func (c *turnCollector) handleNotification(msg serverMessage) error {
	params := msg.params
	if c.scope.threadID != "" && params.threadID != c.scope.threadID {
		return nil
	}
	switch msg.method {
	case methodTurnStarted:
		return c.learnTurnID(params.turn.id)
	case methodTurnCompleted:
		return c.observeCompletion(params.turn)
	case methodItemStarted:
		if c.scope.compaction && params.item.kind == itemCompaction {
			if err := c.learnTurnID(params.turnID); err != nil {
				return err
			}
		}
	}
	if c.belongs(params) {
		c.handleAppEvent(msg)
	}
	return nil
}

func (c *turnCollector) learnTurnID(turnID string) error {
	if turnID == "" {
		return nil
	}
	if c.turnID == "" {
		c.turnID = turnID
		c.releaseParked()
		return nil
	}
	if c.turnID != turnID {
		return fmt.Errorf("%w: codex named turn %q and then turn %q", errTurnIDMismatch, c.turnID, turnID)
	}
	return nil
}

func (c *turnCollector) observeCompletion(turn turnState) error {
	if c.turnID == "" {
		return c.park(turn)
	}
	if turn.id == c.turnID {
		c.complete(turn)
	}
	return nil
}

func (c *turnCollector) park(turn turnState) error {
	if len(c.parked) == maxParkedCompletions {
		return fmt.Errorf("%w (queue of %d): turn %q ended before its id was known", errParkedFull, maxParkedCompletions, turn.id)
	}
	c.parked = append(c.parked, turn)
	return nil
}

func (c *turnCollector) releaseParked() {
	parked := c.parked
	c.parked = nil
	for _, turn := range parked {
		if turn.id == c.turnID {
			c.complete(turn)
			return
		}
	}
}

func (c *turnCollector) belongs(params messageParams) bool {
	return c.turnID == "" || params.turnID == c.turnID
}

func (c *turnCollector) reject(message string) turnResult {
	c.result.IsError = true
	c.result.rejected = true
	c.result.ErrMsg = message
	if c.result.ErrMsg == "" {
		c.result.ErrMsg = "Codex rejected the turn"
	}
	c.emitResult()
	return c.result
}

func (c *turnCollector) outcome() turnResult {
	if c.result.Text == "" {
		c.result.Text = c.deltas.String()
	}
	return c.result
}

func (c *turnCollector) readFailure(err error) (turnResult, error) {
	if !c.observed && !errors.Is(err, errLineTooLong) {
		return c.result, errors.Join(errTurnNotStarted, err)
	}
	return c.result, fmt.Errorf("codex read turn: %w", err)
}

func (c *turnCollector) handleAppEvent(msg serverMessage) {
	params := msg.params
	switch msg.method {
	case methodAgentText:
		if !c.scope.compaction {
			c.appendDelta(params.delta)
		}
	case methodItemStarted:
		c.observeStarted(params.item)
	case methodItemCompleted:
		c.observeCompleted(params.item)
	case methodPatchUpdated:
		c.announcePaths(params.itemID, params.changedPaths)
	case methodError:
		c.observeError(params)
	}
}

func (c *turnCollector) appendDelta(delta string) {
	if delta == "" {
		return
	}
	_, _ = c.deltas.WriteString(delta)
	c.emit(backend.Event{Kind: eventText, Detail: delta})
}

func (c *turnCollector) observeStarted(item threadItem) {
	if c.scope.compaction {
		if item.kind == itemCompaction {
			c.emitToolStart(item, compactionTool, "", "")
		}
		return
	}
	if item.kind == itemCommand {
		c.startCommand(item)
		return
	}
	if item.kind == itemMCPTool {
		c.startMCPTool(item)
		return
	}
	if item.kind == itemFileChange {
		c.announcePaths(item.id, item.changedPaths)
		return
	}
	c.observeItem(item)
}

func (c *turnCollector) announcePaths(itemID string, paths []string) {
	c.pathsByItem[itemID] = mergePaths(c.pathsByItem[itemID], paths)
}

func (c *turnCollector) observeCompleted(item threadItem) {
	if c.scope.compaction {
		if item.kind == itemCompaction {
			c.emitToolDone(item, contracts.ToolCallSucceeded, "")
		}
		return
	}
	if item.kind == itemCommand {
		c.finishCommand(item)
		return
	}
	if item.kind == itemMCPTool {
		c.finishMCPTool(item)
		return
	}
	c.observeItem(item)
}

func (c *turnCollector) observeItem(item threadItem) {
	if item.kind == itemAgentMessage && item.text != "" {
		c.result.Text = item.text
	}
}

func (c *turnCollector) observeError(params messageParams) {
	if params.willRetry {
		return
	}
	c.result.IsError = true
	if params.errorMessage != "" {
		c.result.ErrMsg = params.errorMessage
	}
}

func (c *turnCollector) complete(turn turnState) {
	if turn.status == statusFailed {
		c.result.IsError = true
	}
	if c.result.ErrMsg == "" {
		c.result.ErrMsg = turn.errorMessage
	}
	c.result.completed = true
	c.emitResult()
}

func (c *turnCollector) emitResult() {
	if !c.scope.compaction {
		c.emit(backend.Event{Kind: eventResult, IsError: c.result.IsError})
	}
}

func (c *turnCollector) emit(event backend.Event) {
	if c.onEvent != nil {
		c.onEvent(event)
	}
}
