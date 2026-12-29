package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"sync"

	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/Herrscherd/herrscher-contracts/backend"
)

type approver struct {
	session, bin string
	warn         io.Writer
	warnMu       sync.Mutex
	warned       map[declineWarning]bool
	ask          func(ctx context.Context, bin string, argv []string) ([]byte, error)
}

func newApprover(look func(string) string) *approver {
	gate := backend.ApprovalsFromEnv(look)
	if !gate.Gated {
		return nil
	}
	return &approver{session: gate.Session, bin: gate.Bin, ask: runApprove, warn: os.Stderr}
}

func runApprove(ctx context.Context, bin string, argv []string) ([]byte, error) {
	return exec.CommandContext(ctx, bin, argv...).Output()
}

var (
	errVerdictUnreadable   = errors.New("the approver answer is not a verdict")
	errVerdictMissing      = errors.New("the approver answer names no decision")
	errNoApprovalChannel   = errors.New("the session has no approver and the turn carries no daemon asker")
	errAnswerUnreadable    = errors.New("the daemon answer names no decision")
	errAnswerMismatch      = errors.New("the daemon answered another approval request")
	errUngatedSession      = errors.New("codex session was started without approvals, so a turn that asks for approval cannot be gated")
	errApprovalIDUnusable  = errors.New("the approval request carries no usable id")
	errApprovalChannelLost = errors.New("codex session was put on approval by a turn's asker, and this turn carries no asker or approver")
)

func (a *approver) hasChannel() bool {
	return a != nil && a.ask != nil
}

func (a *approver) allow(ctx context.Context, tool, subject string) bool {
	if a == nil {
		return true
	}
	decision, err := a.decide(ctx, tool, subject)
	if err != nil {
		slog.Error("approval declined: the approver did not answer", "session", a.session, "tool", tool, "error", err)
		return false
	}
	return decision == "allow"
}

func (a *approver) decide(ctx context.Context, tool, subject string) (string, error) {
	if a.ask == nil {
		return "", errNoApprovalChannel
	}
	out, err := a.ask(ctx, a.bin, []string{
		"approve", "ask",
		"--session", a.session,
		"--tool", tool,
		"--subject", subject,
	})
	if err != nil {
		return "", err
	}
	var verdict struct {
		Decision string `json:"decision"`
	}
	if err := json.Unmarshal(out, &verdict); err != nil {
		return "", fmt.Errorf("%w: %w", errVerdictUnreadable, err)
	}
	if verdict.Decision == "" {
		return "", errVerdictMissing
	}
	return verdict.Decision, nil
}

func (a *approver) verdict(ctx context.Context, requestID string, request approvalRequest) bool {
	asker, asked := contracts.ApprovalAskerFrom(ctx)
	if !asked {
		return a.allow(ctx, request.tool, request.subject)
	}
	return askDaemon(ctx, asker, requestID, request)
}

func askDaemon(ctx context.Context, asker contracts.ApprovalAsker, requestID string, request approvalRequest) bool {
	answer, err := requestFromDaemon(ctx, asker, requestID, request)
	if err != nil {
		slog.Error("approval declined: the daemon did not answer", "tool", request.tool, "error", err)
		return false
	}
	return answer.Allowed()
}

func requestFromDaemon(ctx context.Context, asker contracts.ApprovalAsker, requestID string, request approvalRequest) (contracts.ApprovalAnswer, error) {
	if err := ctx.Err(); err != nil {
		return contracts.ApprovalAnswer{}, err
	}
	answer := asker(ctx, contracts.ApprovalRequest{ID: requestID, Tool: request.tool, Subject: request.subject})
	if err := ctx.Err(); err != nil {
		return contracts.ApprovalAnswer{}, err
	}
	if answer.ID != requestID {
		return contracts.ApprovalAnswer{}, errAnswerMismatch
	}
	if _, err := contracts.ParseApprovalDecision(string(answer.Decision)); err != nil {
		return contracts.ApprovalAnswer{}, fmt.Errorf("%w: %w", errAnswerUnreadable, err)
	}
	return answer, nil
}

type approvalRequest struct {
	tool, subject string
}

func approvalSubject(msg serverMessage) (approvalRequest, bool) {
	switch msg.method {
	case methodApproveCommand, methodApproveExec:
		return approvalRequest{tool: toolBash, subject: msg.params.command}, true
	case methodApproveFiles, methodApprovePatch:
		return approvalRequest{tool: toolWrite, subject: strings.Join(msg.params.changedPaths, " ")}, true
	}
	return approvalRequest{}, false
}

func approvalID(msg serverMessage) (string, error) {
	if msg.id.key == "" {
		return "", errApprovalIDUnusable
	}
	return strings.Join(nonEmpty(msg.method, msg.id.key, msg.params.threadID, msg.params.turnID, msg.params.itemID), "/"), nil
}

func nonEmpty(values ...string) []string {
	kept := make([]string, 0, len(values))
	for _, value := range values {
		if value != "" {
			kept = append(kept, value)
		}
	}
	return kept
}

func approvalResponse(answered requestID, allow bool) approvalReply {
	decision := "decline"
	if allow {
		decision = "accept"
	}
	return approvalReply{ID: answered, Result: approvalDecision{Decision: decision}}
}

func approvalPolicy(gated bool) string {
	if gated {
		return "on-request"
	}
	return "never"
}

func approvalsForTurn(turnCtx context.Context, approvals *approver) *approver {
	if approvals != nil {
		return approvals
	}
	if _, asked := contracts.ApprovalAskerFrom(turnCtx); asked {
		return &approver{warn: os.Stderr}
	}
	return nil
}

func answerApproval(ctx context.Context, msg serverMessage, approvals *approver, respondHoldingSendLock func(approvalReply) error) error {
	request, known := approvalSubject(msg)
	if !known {
		return respondHoldingSendLock(approvalResponse(msg.id, approvals.unrecognisedAllowed(ctx, msg.method)))
	}
	approvalKey, err := approvalID(msg)
	if err != nil {
		slog.Error("approval declined: the request carries no usable id", "method", msg.method, "error", err)
		return respondHoldingSendLock(approvalResponse(msg.id, false))
	}
	return respondHoldingSendLock(approvalResponse(msg.id, approvals.verdict(ctx, approvalKey, request)))
}

func (a *approver) unrecognisedAllowed(ctx context.Context, method string) bool {
	if a == nil {
		a = approvalsForTurn(ctx, nil)
	}
	if a == nil {
		return true
	}
	a.warnDeclined(causeUnrecognised, method)
	return false
}

func looksLikeApprovalRequest(method string) bool {
	return strings.HasSuffix(method, "requestApproval") || strings.HasSuffix(method, "Approval")
}

type declineCause int

const (
	causeUnrecognised declineCause = iota + 1
	causeNoTurnID
)

type declineWarning struct {
	cause  declineCause
	method string
}

func (c declineCause) message(method, session string) string {
	if c == causeNoTurnID {
		return fmt.Sprintf("herrscher: approval request %q declined: it carries no turn id\n", method)
	}
	return fmt.Sprintf("herrscher: unrecognised approval request %q declined in session %q\n", method, session)
}

func (a *approver) warnDeclined(cause declineCause, method string) {
	if a == nil || !looksLikeApprovalRequest(method) {
		return
	}
	a.warnMu.Lock()
	defer a.warnMu.Unlock()
	key := declineWarning{cause: cause, method: method}
	if a.warned[key] {
		return
	}
	if a.warned == nil {
		a.warned = make(map[declineWarning]bool)
	}
	a.warned[key] = true
	writer := a.warn
	if writer == nil {
		writer = os.Stderr
	}
	writeWarning(writer, cause.message(method, a.session))
}

func warnerFor(approvals *approver) *approver {
	if approvals != nil {
		return approvals
	}
	return &approver{warn: os.Stderr}
}

func approverFromEnv() *approver { return newApprover(os.Getenv) }

func warnOneShotUngated(approvals *approver, diagnostics io.Writer) {
	if approvals == nil {
		return
	}
	writeWarning(diagnostics, fmt.Sprintf("herrscher: codex exec has no approval channel, so session %q runs ungated on this path\n", approvals.session))
}

func writeWarning(w io.Writer, message string) {
	if _, err := io.WriteString(w, message); err != nil {
		slog.Warn("approval warning not written", "error", err)
	}
}
