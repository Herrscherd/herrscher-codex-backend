package codex

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/Herrscherd/herrscher-contracts/plugin"
)

const (
	fakeAppServerEnv  = "HERRSCHER_FAKE_APP_SERVER"
	fakeHeartbeatEnv  = "HERRSCHER_FAKE_HEARTBEAT"
	fakeModeEnv       = "HERRSCHER_FAKE_MODE"
	fakeWitnessEnv    = "HERRSCHER_FAKE_WITNESS"
	heartbeatModeName = "heartbeat"
)

func TestDiscoveryOpensItsSessionInTheOrderCodexExpects(t *testing.T) {
	var written bytes.Buffer
	replies := bufio.NewReader(strings.NewReader(`{"id":0,"result":{}}` + "\n"))
	if err := runSession(&written, replies, func(*rpcSession) error { return nil }); err != nil {
		t.Fatal(err)
	}
	const want = `{"id":0,"method":"initialize","params":{"clientInfo":{"name":"herrscher","version":"discovery"},"capabilities":{}}}
{"method":"initialized"}
`
	if written.String() != want {
		t.Fatalf("written = %s, want %s", written.String(), want)
	}
}

func TestDiscoveryWaitsForTheAnswerToItsOwnRequest(t *testing.T) {
	requests := map[string]string{
		"a request on another kind of id": `{"id":"approval-1","method":"item/tool/requestUserInput","params":{}}`,
		"a request on the same id":        `{"id":0,"method":"item/tool/requestUserInput","params":{}}`,
		"an answer to another request":    `{"id":7,"result":{}}`,
		"an answer on a fraction":         `{"id":0.5,"result":{}}`,
	}
	for name, before := range requests {
		t.Run(name, func(t *testing.T) {
			lines := before + "\n" + `{"id":0,"error":{"message":"the real answer"}}` + "\n"
			err := runSession(io.Discard, bufio.NewReader(strings.NewReader(lines)), func(*rpcSession) error { return nil })
			if !errors.Is(err, errCodexRPC) || !strings.Contains(err.Error(), "the real answer") {
				t.Fatalf("err = %v, want the refusal codex answered", err)
			}
		})
	}
}

func TestDiscoveryStopsOnALineThatIsNotJSON(t *testing.T) {
	replies := bufio.NewReader(strings.NewReader("not json\n"))
	err := runSession(io.Discard, replies, func(*rpcSession) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "decode app-server frame") {
		t.Fatalf("err = %v, want the line refused", err)
	}
}

func leakyStderrSecrets() []string {
	return []string{
		"ghp_0123456789abcdefghijklmnopqrstuvwxyz",
		"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.c2lnbmF0dXJl",
		"AKIAIOSFODNN7EXAMPLE",
		"https://user:hunter2@git.example",
		"-----BEGIN PRIVATE KEY-----",
		"auth=zz1",
		"refresh=zz2",
		"sessionid=zz3",
		"api_key=sk-xyz",
		"Bearer sk-live-123",
	}
}

func TestMain(m *testing.M) {
	if os.Getenv(fakeAppServerEnv) == "1" {
		fakeAppServerMain()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func fileSize(t *testing.T, path string) int64 {
	t.Helper()
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return info.Size()
}

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &buf
}

func fakeCodexCommand(t *testing.T, mode string) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(fakeAppServerEnv, "1")
	t.Setenv(fakeModeEnv, mode)
	return self
}

func envWith(command string) func(string) string {
	return func(name string) string {
		if name == "CODEX_CMD" {
			return command
		}
		return ""
	}
}

func TestDiscoverListsModelsAcrossPages(t *testing.T) {
	command := fakeCodexCommand(t, "pages")
	models, err := discover(context.Background(), plugin.DiscoveryAccess{Getenv: envWith(command)})
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 3 || models[0].ID != "gpt-7" || models[1].ID != "gpt-secret" || models[2].ID != "gpt-8" {
		t.Fatalf("models = %+v", models)
	}
	if models[0].Hidden || !models[0].Default || !models[1].Hidden || models[1].Default {
		t.Fatalf("models = %+v, want the first as the default and the second hidden", models)
	}
	if models[0].Label != "GPT-7" || models[0].Arg != "gpt-7" || models[0].Route != contracts.RouteNative {
		t.Fatalf("first model = %+v", models[0])
	}
	if strings.Join(models[0].Efforts, ",") != "low,high" {
		t.Fatalf("efforts = %v", models[0].Efforts)
	}
	if models[2].Label != "" || models[2].Efforts != nil {
		t.Fatalf("third model = %+v, want no label and no efforts", models[2])
	}
}

func TestDiscoverReportsRPCError(t *testing.T) {
	command := fakeCodexCommand(t, "rpcerror")
	_, err := discover(context.Background(), plugin.DiscoveryAccess{Getenv: envWith(command)})
	if !errors.Is(err, errCodexRPC) {
		t.Fatalf("err = %v, want errCodexRPC", err)
	}
}

func TestDiscoverMissingBinaryIsAnError(t *testing.T) {
	_, err := discover(context.Background(), plugin.DiscoveryAccess{Getenv: envWith(filepath.Join(t.TempDir(), "absent"))})
	if err == nil {
		t.Fatal("missing binary listed models")
	}
}

func TestDiscoverStopsWhenDeadlinePasses(t *testing.T) {
	command := fakeCodexCommand(t, "hang")
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	started := time.Now()
	_, err := discover(ctx, plugin.DiscoveryAccess{Getenv: envWith(command)})
	if err == nil {
		t.Fatal("a hanging app-server listed models")
	}
	if elapsed := time.Since(started); elapsed > 10*time.Second {
		t.Fatalf("discover took %v past its deadline", elapsed)
	}
}

func TestDiscoverKeepsTheAnswerOfAServerThatOutlivesItsStdin(t *testing.T) {
	command := fakeCodexCommand(t, "linger")
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	models, err := discover(ctx, plugin.DiscoveryAccess{Getenv: envWith(command)})
	if err != nil {
		t.Fatalf("err = %v, want the models answered before the deadline", err)
	}
	if len(models) != 3 {
		t.Fatalf("models = %+v", models)
	}
}

func TestDiscoverRefusesOversizedFrame(t *testing.T) {
	command := fakeCodexCommand(t, "giant")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := discover(ctx, plugin.DiscoveryAccess{Getenv: envWith(command)})
	if !errors.Is(err, errFrameTooLarge) {
		t.Fatalf("err = %v, want errFrameTooLarge", err)
	}
}

func TestDiscoverDeadlineKillsGrandchildHoldingStdout(t *testing.T) {
	heartbeat := filepath.Join(t.TempDir(), "heartbeat")
	t.Setenv(fakeHeartbeatEnv, heartbeat)
	command := fakeCodexCommand(t, "grandchild")
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	started := time.Now()
	_, err := discover(ctx, plugin.DiscoveryAccess{Getenv: envWith(command)})
	if err == nil {
		t.Fatal("a hanging app-server listed models")
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("discover took %v past its 1.5s deadline", elapsed)
	}
	requireHeartbeatStopped(t, heartbeat)
}

func TestDiscoverKillsTheGrandchildOfARefusedSession(t *testing.T) {
	heartbeat := filepath.Join(t.TempDir(), "heartbeat")
	t.Setenv(fakeHeartbeatEnv, heartbeat)
	command := fakeCodexCommand(t, "refusedgrandchild")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	_, err := discover(ctx, plugin.DiscoveryAccess{Getenv: envWith(command)})
	if !errors.Is(err, errCodexRPC) {
		t.Fatalf("err = %v, want errCodexRPC", err)
	}
	requireHeartbeatStopped(t, heartbeat)
}

func requireHeartbeatStopped(t *testing.T, heartbeat string) {
	t.Helper()
	before := fileSize(t, heartbeat)
	if before == 0 {
		t.Fatal("grandchild never started")
	}
	time.Sleep(300 * time.Millisecond)
	if after := fileSize(t, heartbeat); after != before {
		t.Fatalf("grandchild still writing after its command returned: %d -> %d bytes", before, after)
	}
}

func TestDiscoverKeepsStderrOutOfErrorAndLog(t *testing.T) {
	logged := captureLog(t)
	command := fakeCodexCommand(t, "flood")
	_, err := discover(context.Background(), plugin.DiscoveryAccess{Getenv: envWith(command)})
	if err == nil {
		t.Fatal("a silent app-server listed models")
	}
	if strings.Contains(err.Error(), "app-server boot") {
		t.Fatalf("stderr reached the returned error: %v", err)
	}
	if !strings.Contains(logged.String(), "stderr_bytes=") {
		t.Fatalf("stderr size not logged: %s", logged)
	}
	if logged.Len() > 1024 {
		t.Fatalf("log carries %d bytes, stderr content must not be logged", logged.Len())
	}
}

func TestDiscoverLogsNoStderrContent(t *testing.T) {
	logged := captureLog(t)
	command := fakeCodexCommand(t, "leaky")
	_, err := discover(context.Background(), plugin.DiscoveryAccess{Getenv: envWith(command)})
	if err == nil {
		t.Fatal("a silent app-server listed models")
	}
	text := logged.String()
	if !strings.Contains(text, "stderr_bytes=") || !strings.Contains(text, "exit_code=") {
		t.Fatalf("failure not logged with its size and exit code: %s", text)
	}
	for _, secret := range leakyStderrSecrets() {
		if strings.Contains(text, secret) {
			t.Fatalf("log carries %q: %s", secret, text)
		}
	}
}

func TestDiscoverGatewayOnlyNeverRunsNativeCLI(t *testing.T) {
	witness := filepath.Join(t.TempDir(), "witness")
	t.Setenv(fakeWitnessEnv, witness)
	command := fakeCodexCommand(t, "list")
	gateway, err := contracts.NewGatewayCreds("https://gateway.example", "gw-token")
	if err != nil {
		t.Fatal(err)
	}

	models, err := discover(context.Background(), plugin.DiscoveryAccess{Gateway: gateway, Policy: contracts.PolicyGatewayOnly, Getenv: envWith(command)})
	if err != nil || models != nil {
		t.Fatalf("discover = %v, %v; want nil, nil", models, err)
	}
	if _, statErr := os.Stat(witness); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("native CLI ran under gateway-only (witness: %v)", statErr)
	}
}

func TestDiscoverAllPolicyListsNativeWithGatewayConfigured(t *testing.T) {
	witness := filepath.Join(t.TempDir(), "witness")
	t.Setenv(fakeWitnessEnv, witness)
	command := fakeCodexCommand(t, "list")
	gateway, err := contracts.NewGatewayCreds("https://gateway.example", "gw-token")
	if err != nil {
		t.Fatal(err)
	}

	models, err := discover(context.Background(), plugin.DiscoveryAccess{Gateway: gateway, Policy: contracts.PolicyAll, Getenv: envWith(command)})
	if err != nil {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(witness); statErr != nil {
		t.Fatalf("native CLI did not run under PolicyAll: %v", statErr)
	}
	if len(models) != 3 || models[0].ID != "gpt-7" || models[0].Route != contracts.RouteNative || models[1].Route != contracts.RouteNative {
		t.Fatalf("models = %+v, want the native listing", models)
	}
}

func TestDiscoverListsTheModelsOfTheAccountAskedFor(t *testing.T) {
	t.Setenv(envCodexHome, "/host/codex")
	tests := map[string]string{"profile": "/profiles/work", "native": ""}
	for name, home := range tests {
		t.Run(name, func(t *testing.T) {
			witness := filepath.Join(t.TempDir(), "witness")
			t.Setenv(fakeWitnessEnv, witness)
			command := fakeCodexCommand(t, "list")
			getenv := func(variable string) string {
				if variable == envCodexHome {
					return home
				}
				return envWith(command)(variable)
			}

			if _, err := discover(t.Context(), plugin.DiscoveryAccess{Getenv: getenv}); err != nil {
				t.Fatal(err)
			}
			seen, err := os.ReadFile(witness)
			if err != nil {
				t.Fatal(err)
			}
			if string(seen) != home {
				t.Fatalf("codex ran on %q, want the account at %q", seen, home)
			}
		})
	}
}

func TestDiscoverAnswersSignedOutInsteadOfTheBuiltInCatalog(t *testing.T) {
	logged := captureLog(t)
	command := fakeCodexCommand(t, "signedout")
	models, err := discover(t.Context(), plugin.DiscoveryAccess{Getenv: envWith(command)})
	if !errors.Is(err, plugin.ErrSignedOut) || models != nil {
		t.Fatalf("discover = %+v, %v; want ErrSignedOut", models, err)
	}
	if logged.Len() != 0 {
		t.Fatalf("a missing login is logged as a failure: %s", logged)
	}
}

func TestDiscoverListsTheModelsOfAProviderThatNeedsNoOpenAILogin(t *testing.T) {
	command := fakeCodexCommand(t, "ownprovider")
	models, err := discover(t.Context(), plugin.DiscoveryAccess{Getenv: envWith(command)})
	if err != nil || len(models) != 3 {
		t.Fatalf("discover = %+v, %v; want the three models", models, err)
	}
}

func fakeAppServerMain() {
	mode := os.Getenv(fakeModeEnv)
	if witness := os.Getenv(fakeWitnessEnv); witness != "" {
		if err := os.WriteFile(witness, []byte(os.Getenv(envCodexHome)), 0o600); err != nil {
			panic(err)
		}
	}
	if mode == heartbeatModeName {
		beat(os.Getenv(fakeHeartbeatEnv))
	}
	if mode == execLeavesChild || mode == execWaitsForChild {
		reply(os.Stdout, `{"type":"item.completed","item":{"type":"agent_message","text":"done"}}`)
		startHeartbeatChild()
		waitForHeartbeat(context.Background(), os.Getenv(fakeHeartbeatEnv))
		if mode == execLeavesChild {
			return
		}
		time.Sleep(time.Hour)
	}
	serveFakeAppServer(os.Stdin, os.Stdout, mode)
	if mode == "linger" {
		time.Sleep(time.Hour)
	}
}

func beat(path string) {
	for {
		file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			panic(err)
		}
		if _, err := file.WriteString("beat\n"); err != nil {
			panic(err)
		}
		if err := file.Close(); err != nil {
			panic(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func startHeartbeatChild() {
	self, err := os.Executable()
	if err != nil {
		panic(err)
	}
	child := exec.CommandContext(context.Background(), self)
	child.Env = append(os.Environ(), fakeAppServerEnv+"=1", fakeModeEnv+"="+heartbeatModeName)
	child.Stdout = os.Stdout
	if err := child.Start(); err != nil {
		panic(err)
	}
}

func waitForHeartbeat(ctx context.Context, path string) {
	for ctx.Err() == nil {
		if info, err := os.Stat(path); err == nil && info.Size() > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func reply(out *os.File, line string) {
	if _, err := out.WriteString(line + "\n"); err != nil {
		panic(err)
	}
}

func replyTo(out *os.File, request, fields string) {
	message, err := parseServerMessage([]byte(request))
	if err != nil {
		panic(err)
	}
	reply(out, fmt.Sprintf(`{"id":%s,%s}`, message.id.wire, fields))
}

func serveFakeAppServer(in, out *os.File, mode string) {
	switch mode {
	case "flood":
		if _, err := os.Stderr.WriteString("app-server boot\n" + strings.Repeat("x", 100000)); err != nil {
			panic(err)
		}
		return
	case "leaky":
		if _, err := os.Stderr.WriteString("app-server boot\n" + strings.Join(leakyStderrSecrets(), "\n") + "\n"); err != nil {
			panic(err)
		}
		return
	}
	scanner := bufio.NewScanner(in)
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case strings.Contains(line, `"method":"initialize"`):
			replyTo(out, line, `"result":{"userAgent":"fake"}`)
		case strings.Contains(line, `"method":"thread/start"`):
			startHeartbeatChild()
			waitForHeartbeat(context.Background(), os.Getenv(fakeHeartbeatEnv))
			replyTo(out, line, `"method":"item/tool/requestUserInput","params":{}`)
			replyTo(out, line, `"result":{"thread":{"id":"thread-1"}}`)
		case strings.Contains(line, `"method":"account/read"`):
			answerAccountRead(out, mode)
		case strings.Contains(line, `"method":"model/list"`):
			if mode == "grandchild" {
				startHeartbeatChild()
			}
			if mode == "hang" || mode == "grandchild" {
				time.Sleep(time.Hour)
			}
			answerModelList(out, mode, line)
		}
	}
}

func answerAccountRead(out *os.File, mode string) {
	switch mode {
	case "signedout":
		reply(out, `{"id":2,"result":{"account":null,"requiresOpenaiAuth":true}}`)
	case "ownprovider":
		reply(out, `{"id":2,"result":{"account":null,"requiresOpenaiAuth":false}}`)
	default:
		reply(out, `{"id":2,"result":{"account":{"type":"chatgpt"},"requiresOpenaiAuth":true}}`)
	}
}

func answerModelList(out *os.File, mode, request string) {
	if mode == "giant" {
		reply(out, strings.Repeat("x", discoverFrameMax+1))
		return
	}
	if mode == "refusedgrandchild" {
		startHeartbeatChild()
		waitForHeartbeat(context.Background(), os.Getenv(fakeHeartbeatEnv))
	}
	if mode == "rpcerror" || mode == "refusedgrandchild" {
		reply(out, `{"id":1,"error":{"code":-32000,"message":"no login"}}`)
		return
	}
	if strings.Contains(request, `"cursor":"next"`) {
		reply(out, `{"id":1,"result":{"data":[{"model":"gpt-8","displayName":"","hidden":false,"supportedReasoningEfforts":[]}],"nextCursor":null}}`)
		return
	}
	reply(out, `{"method":"notice","params":{}}`)
	reply(out, `{"id":1,"method":"item/tool/requestUserInput","params":{}}`)
	reply(out, `{"id":1,"result":{"data":[{"model":"gpt-7","displayName":"GPT-7","hidden":false,"isDefault":true,"supportedReasoningEfforts":[{"reasoningEffort":"low"},{"reasoningEffort":"high"}]},{"model":"gpt-secret","displayName":"Hidden","hidden":true,"supportedReasoningEfforts":[]}],"nextCursor":"next"}}`)
}

func TestDiscoveredCodexModelsCarryNoWindow(t *testing.T) {
	specs := specsFromCodex([]codexModel{{Model: "gpt-7", DisplayName: "GPT-7"}})
	if len(specs) != 1 {
		t.Fatalf("specs = %d, want 1", len(specs))
	}
	if specs[0].ContextWindow != 0 {
		t.Fatalf("discovered spec carries window %d; the app-server does not publish it", specs[0].ContextWindow)
	}
}
