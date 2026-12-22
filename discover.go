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
	"slices"
	"strings"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

const (
	defaultDiscoverCmd    = "codex"
	discoverPageLimit     = 200
	discoverMaxPages      = 20
	appServerInitializeID = 0
	appServerCallID       = 1
	appServerAccountID    = 2
	accountReadMethod     = "account/read"
	discoverFrameMax      = 4 << 20
	discoverWaitDelay     = 2 * time.Second
)

var (
	errCodexRPC       = errors.New("codex app-server refused the request")
	errModelListPages = errors.New("model/list paginates past the page limit")
	errFrameTooLarge  = errors.New("app-server frame exceeds the size limit")
)

type rpcFrame struct {
	ID     *int            `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *rpcFrameError  `json:"error"`
}

type rpcFrameError struct {
	Message string `json:"message"`
}

type accountState struct {
	Account *struct {
		Type string `json:"type"`
	} `json:"account"`
	RequiresOpenAIAuth bool `json:"requiresOpenaiAuth"`
}

func (s accountState) isSignedOut() bool {
	return s.Account == nil && s.RequiresOpenAIAuth
}

type modelListPage struct {
	Data       []codexModel `json:"data"`
	NextCursor *string      `json:"nextCursor"`
}

type codexModel struct {
	Model                    string            `json:"model"`
	DisplayName              string            `json:"displayName"`
	Hidden                   bool              `json:"hidden"`
	IsDefault                bool              `json:"isDefault"`
	SupportedReasoningEffort []reasoningOption `json:"supportedReasoningEfforts"`
}

type reasoningOption struct {
	ReasoningEffort string `json:"reasoningEffort"`
}

func discover(ctx context.Context, access contracts.DiscoveryAccess) ([]contracts.ModelSpec, error) {
	if !access.Policy.Allows(contracts.RouteNative) {
		return nil, nil
	}
	command := strings.TrimSpace(access.Getenv("CODEX_CMD"))
	if command == "" {
		command = defaultDiscoverCmd
	}
	models, err := listAppServerModels(ctx, command, profileEnv(access.Getenv))
	if err != nil {
		return nil, err
	}
	return specsFromCodex(models), nil
}

func listAppServerModels(ctx context.Context, command string, env []string) ([]codexModel, error) {
	var models []codexModel
	var login accountState
	err := callAppServer(ctx, []string{command}, env, func(session *rpcSession) error {
		var err error
		if login, err = readAccount(session); err != nil || login.isSignedOut() {
			return err
		}
		models, err = listAllModels(session)
		return err
	})
	if err != nil {
		return nil, err
	}
	if login.isSignedOut() {
		return nil, contracts.ErrSignedOut
	}
	return models, nil
}

func readAccount(session *rpcSession) (accountState, error) {
	raw, err := session.request(appServerAccountID, accountReadMethod, map[string]any{"refreshToken": false})
	if err != nil {
		return accountState{}, err
	}
	var state accountState
	if err := json.Unmarshal(raw, &state); err != nil {
		return accountState{}, fmt.Errorf("decode %s: %w", accountReadMethod, err)
	}
	return state, nil
}

func callAppServer(ctx context.Context, argv, env []string, call func(*rpcSession) error) error {
	cmd := exec.CommandContext(ctx, argv[0], slices.Concat(argv[1:], []string{"app-server", "--listen", "stdio://"})...)
	configureChild(cmd)
	cmd.WaitDelay = discoverWaitDelay
	cmd.Env = env
	stderr := &stderrCounter{}
	cmd.Stderr = stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("open app-server stdin: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("open app-server stdout: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start app-server: %w", err)
	}
	sessionErr := runSession(stdin, bufio.NewReader(stdout), call)
	if sessionErr != nil {
		if killErr := killProcessTree(cmd); killErr != nil {
			sessionErr = errors.Join(sessionErr, killErr)
		}
	}
	closeErr := stdin.Close()
	waitErr := cmd.Wait()
	switch {
	case sessionErr != nil:
		return logAppServerFailure(sessionErr, waitErr, stderr.bytes)
	case closeErr != nil:
		return fmt.Errorf("close app-server stdin: %w", closeErr)
	case waitErr != nil && ctx.Err() == nil:
		return logAppServerFailure(fmt.Errorf("app-server exited: %w", waitErr), waitErr, stderr.bytes)
	}
	return nil
}

type stderrCounter struct {
	bytes int
}

func (c *stderrCounter) Write(data []byte) (int, error) {
	c.bytes += len(data)
	return len(data), nil
}

func logAppServerFailure(err, waitErr error, stderrBytes int) error {
	slog.Warn("app-server failed", "error", err, "exit_code", exitCode(waitErr), "stderr_bytes", stderrBytes)
	return err
}

func killAfterTreeFailure(process *os.Process, treeErr error) error {
	slog.Warn("taskkill failed, killing the app-server process only", "error", treeErr)
	err := process.Kill()
	if err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	return nil
}

func exitCode(err error) int {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return 0
}

func runSession(in io.Writer, out *bufio.Reader, call func(*rpcSession) error) error {
	session := &rpcSession{in: in, out: out}
	if _, err := session.request(appServerInitializeID, "initialize", map[string]any{
		"clientInfo":   map[string]string{"name": "herrscher", "version": "discovery"},
		"capabilities": make(map[string]any),
	}); err != nil {
		return err
	}
	if err := session.notify("initialized"); err != nil {
		return err
	}
	return call(session)
}

func listAllModels(session *rpcSession) ([]codexModel, error) {
	var models []codexModel
	cursor := ""
	for range discoverMaxPages {
		params := map[string]any{"includeHidden": true, "limit": discoverPageLimit}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := session.request(appServerCallID, "model/list", params)
		if err != nil {
			return nil, err
		}
		var result modelListPage
		if err := json.Unmarshal(raw, &result); err != nil {
			return nil, fmt.Errorf("decode model/list: %w", err)
		}
		models = append(models, result.Data...)
		if result.NextCursor == nil || *result.NextCursor == "" {
			return models, nil
		}
		cursor = *result.NextCursor
	}
	return nil, errModelListPages
}

func specsFromCodex(models []codexModel) []contracts.ModelSpec {
	var specs []contracts.ModelSpec
	seen := make(map[string]bool)
	for _, model := range models {
		if model.Model == "" || seen[model.Model] {
			continue
		}
		seen[model.Model] = true
		specs = append(specs, contracts.ModelSpec{
			ID:      model.Model,
			Label:   model.DisplayName,
			Arg:     model.Model,
			Efforts: efforts(model.SupportedReasoningEffort),
			Route:   contracts.RouteNative,
			Hidden:  model.Hidden,
			Default: model.IsDefault,
		})
	}
	return specs
}

func efforts(options []reasoningOption) []string {
	var names []string
	for _, option := range options {
		if option.ReasoningEffort != "" {
			names = append(names, option.ReasoningEffort)
		}
	}
	return names
}

type rpcSession struct {
	in  io.Writer
	out *bufio.Reader
}

func (s *rpcSession) notify(method string) error {
	return s.write(map[string]any{"method": method})
}

func (s *rpcSession) request(requestID int, method string, params any) (json.RawMessage, error) {
	if err := s.write(map[string]any{"id": requestID, "method": method, "params": params}); err != nil {
		return nil, err
	}
	for {
		frame, err := s.readFrame()
		if err != nil {
			return nil, err
		}
		if frame.ID == nil || *frame.ID != requestID {
			continue
		}
		if frame.Error != nil {
			return nil, fmt.Errorf("%w: %s", errCodexRPC, frame.Error.Message)
		}
		return frame.Result, nil
	}
}

func (s *rpcSession) write(frame map[string]any) error {
	line, err := json.Marshal(frame)
	if err != nil {
		return fmt.Errorf("encode rpc frame: %w", err)
	}
	if _, err := s.in.Write(append(line, '\n')); err != nil {
		return fmt.Errorf("write rpc frame: %w", err)
	}
	return nil
}

func (s *rpcSession) readFrame() (rpcFrame, error) {
	line, err := readBoundedLine(s.out, discoverFrameMax)
	if err != nil && (!errors.Is(err, io.EOF) || len(line) == 0) {
		return rpcFrame{}, fmt.Errorf("read app-server: %w", err)
	}
	var frame rpcFrame
	if decodeErr := json.Unmarshal(line, &frame); decodeErr != nil {
		return rpcFrame{}, fmt.Errorf("decode app-server frame: %w", decodeErr)
	}
	return frame, nil
}

func readBoundedLine(reader *bufio.Reader, limit int) ([]byte, error) {
	var line []byte
	for {
		chunk, err := reader.ReadSlice('\n')
		if len(line)+len(chunk) > limit {
			return nil, errFrameTooLarge
		}
		line = append(line, chunk...)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return line, err
	}
}
