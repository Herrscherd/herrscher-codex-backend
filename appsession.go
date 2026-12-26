package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"sync"

	"github.com/Herrscherd/herrscher-backend-kit/child"
	contracts "github.com/Herrscherd/herrscher-contracts"
)

type turnResult struct {
	Text      string
	ThreadID  string
	IsError   bool
	ErrMsg    string
	rejected  bool
	completed bool
}

type turnOutcome struct {
	turn turnResult
	err  error
}

type appSession struct {
	mu                 sync.Mutex
	stdin              io.WriteCloser
	out                *bufio.Reader
	outClose           io.Closer
	cmd                *exec.Cmd
	threadID           string
	model, effort, dir string
	nextID             int
	approvalsIfGated   *approver
	closeOnce          sync.Once
	closeErr           error
}

func newAppSession(stdin io.WriteCloser, out io.Reader) *appSession {
	session := &appSession{stdin: stdin, out: bufio.NewReader(out), nextID: 1}
	if c, ok := out.(io.Closer); ok {
		session.outClose = c
	}
	return session
}

func initializeRequest(requestID int) rpcRequest {
	client := clientInfo{Name: "herrscher_codex_backend", Title: "Herrscher Codex Backend", Version: "0.1.0"}
	return rpcRequest{ID: requestID, Method: methodInitialize, Params: initializeParams{ClientInfo: client}}
}

func threadStartRequest(requestID int, model, dir, resume string) rpcRequest {
	if resume != "" {
		return rpcRequest{ID: requestID, Method: methodThreadResume, Params: threadResumeParams{ThreadID: resume, ExcludeTurns: true}}
	}
	return rpcRequest{ID: requestID, Method: methodThreadStart, Params: threadStartParams{Model: model, Cwd: dir}}
}

func turnStartRequest(requestID int, thread, text, model, effort string) rpcRequest {
	return rpcRequest{ID: requestID, Method: methodTurnStart, Params: turnStartParams{
		ThreadID: thread,
		Input:    []textInput{{Type: contentText, Text: text}},
		Model:    model,
		Effort:   effort,
	}}
}

func (s *appSession) reply(reply approvalReply) error {
	return s.write(reply)
}

func (s *appSession) write(msg any) error {
	payload, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	payload = append(payload, '\n')
	_, err = s.stdin.Write(payload)
	return err
}

func (s *appSession) waitResponse(requestID int) (serverMessage, error) {
	for {
		line, err := readLine(s.out)
		if len(line) > 0 {
			if msg, parseErr := parseServerMessage(line); parseErr == nil && msg.answers(requestID) {
				return msg, msg.refusal()
			}
		}
		if err != nil {
			return serverMessage{}, err
		}
	}
}

func (s *appSession) initialize(resume string) error {
	if err := s.write(initializeRequest(s.nextID)); err != nil {
		return err
	}
	requestID := s.nextID
	s.nextID++
	if _, err := s.waitResponse(requestID); err != nil {
		return err
	}
	if err := s.write(rpcNotice{Method: methodInitialized, Params: noParams{}}); err != nil {
		return err
	}
	requestID = s.nextID
	s.nextID++
	if err := s.write(threadStartRequest(requestID, s.model, s.dir, resume)); err != nil {
		return err
	}
	msg, err := s.waitResponse(requestID)
	if err != nil {
		return err
	}
	s.threadID = msg.resultThreadID
	if s.threadID == "" {
		s.threadID = resume
	}
	if s.threadID == "" {
		return errNoThreadID
	}
	return nil
}

func startAppSession(lifetimeCtx, turnCtx context.Context, base []string, model, effort, dir string, verbose bool, resume string, env map[string]string, approvals *approver) (*appSession, error) {
	approvals = approvalsForTurn(turnCtx, approvals)
	argv := appServerArgv(base, approvals != nil, selfToolsArgs(dir, env))
	cmd := child.Command{Argv: argv, Dir: dir, Env: contracts.MergeEnv(os.Environ(), env)}.Cmd(lifetimeCtx)
	cmd.WaitDelay = appServerWaitDelay
	stderr := newChildLog(dir, env)
	cmd.Stderr = stderr
	if verbose {
		cmd.Stderr = io.MultiWriter(os.Stderr, stderr)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	session := newAppSession(stdin, out)
	session.cmd = cmd
	session.model = model
	session.effort = effort
	session.dir = dir
	session.approvalsIfGated = approvals
	if err := session.initializeWithinTurn(turnCtx, resume); err != nil {
		closeErr := session.Close()
		failure := startFailure(err, stderr.text())
		if closeErr != nil {
			return nil, errors.Join(failure, closeErr)
		}
		return nil, failure
	}
	return session, nil
}

func startFailure(cause error, stderr string) error {
	if stderr == "" || isContextError(cause) {
		return cause
	}
	return fmt.Errorf("codex app-server: %w: %s", cause, stderr)
}

func (s *appSession) initializeWithinTurn(ctx context.Context, resume string) error {
	done := make(chan error, 1)
	go func() { done <- s.initialize(resume) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		s.abortAndJoinHandshake(done)
		return ctx.Err()
	}
}

func (s *appSession) abortAndJoinHandshake(done <-chan error) {
	s.abort()
	if initErr := <-done; initErr != nil {
		slog.Debug("initialize ended with the aborted session", "error", initErr)
	}
}

func (s *appSession) Send(ctx context.Context, text string, onEvent func(contracts.BackendEvent)) (turnResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-ctx.Done():
		return turnResult{}, ctx.Err()
	default:
	}
	requestID := s.nextID
	s.nextID++
	if err := s.write(turnStartRequest(requestID, s.threadID, text, s.model, s.effort)); err != nil {
		return turnResult{}, errors.Join(errTurnNotStarted, err)
	}
	return s.awaitTurn(ctx, turnScope{threadID: s.threadID, requestID: requestID}, onEvent)
}

func (s *appSession) awaitTurn(ctx context.Context, scope turnScope, onEvent func(contracts.BackendEvent)) (turnResult, error) {
	result := make(chan turnOutcome, 1)
	go func() {
		tr, err := readTurn(ctx, s.out, scope, onEvent, s.approvalsIfGated, s.reply)
		result <- turnOutcome{turn: tr, err: err}
	}()
	select {
	case done := <-result:
		return done.turn, done.err
	case <-ctx.Done():
		s.abort()
		<-result
		return turnResult{}, ctx.Err()
	}
}

func (s *appSession) Close() error {
	s.abort()
	return s.closeErr
}

func (s *appSession) abort() {
	s.closeOnce.Do(func() { s.closeErr = s.release() })
}

func (s *appSession) release() error {
	var errs []error
	if s.stdin != nil {
		errs = append(errs, s.stdin.Close())
	}
	if s.outClose != nil {
		errs = append(errs, s.outClose.Close())
	}
	if s.cmd != nil && s.cmd.Process != nil {
		errs = append(errs, s.stopProcess())
	}
	return errors.Join(errs...)
}

func (s *appSession) stopProcess() error {
	killErr := s.cmd.Cancel()
	waitErr := s.cmd.Wait()
	_, isExit := errors.AsType[*exec.ExitError](waitErr)
	if killErr == nil && (isExit || errors.Is(waitErr, exec.ErrWaitDelay)) {
		waitErr = nil
	}
	return errors.Join(killErr, waitErr)
}
