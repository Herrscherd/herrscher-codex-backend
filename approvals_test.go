package codex

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/Herrscherd/herrscher-contracts/backend"
	"github.com/Herrscherd/herrscher-contracts/plugin"
)

func gatedEnv(session string) func(string) string {
	return func(k string) string {
		switch k {
		case backend.EnvApprovalsMode:
			return "strict"
		case backend.EnvApprovalsSession:
			return session
		case backend.EnvApprovalsBin:
			return "/opt/herrscher"
		}
		return ""
	}
}

func TestNewApproverNeedsTheWholeEnvironment(t *testing.T) {
	if newApprover(gatedEnv("api")) == nil {
		t.Fatal("a complete environment produced no approver")
	}
	for _, drop := range []string{backend.EnvApprovalsMode, backend.EnvApprovalsSession, backend.EnvApprovalsBin} {
		full := gatedEnv("api")
		if newApprover(func(k string) string {
			if k == drop {
				return ""
			}
			return full(k)
		}) != nil {
			t.Fatalf("missing %s still produced an approver", drop)
		}
	}
	if newApprover(func(k string) string {
		if k == backend.EnvApprovalsMode {
			return "bypass"
		}
		return gatedEnv("api")(k)
	}) != nil {
		t.Fatal("bypass produced an approver")
	}
}

func TestAllowAsksTheDaemonAndReadsItsVerdict(t *testing.T) {
	var got []string
	a := &approver{session: "api", bin: "/opt/herrscher", ask: func(_ context.Context, _ string, argv []string) ([]byte, error) {
		got = argv
		return []byte(`{"decision":"deny","reason":"no"}`), nil
	}}
	if a.allow(context.Background(), "Bash", "git push --force") {
		t.Fatal("a denied call was allowed")
	}
	want := []string{"approve", "ask", "--session", "api", "--tool", "Bash", "--subject", "git push --force"}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("argv = %v, want %v", got, want)
	}
}

func TestAllowDeclinesWhenTheApproverFails(t *testing.T) {
	dir := t.TempDir()
	failing := filepath.Join(dir, "failing")
	if err := os.WriteFile(failing, []byte("#!/bin/sh\nexit 3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	passing := filepath.Join(dir, "passing")
	if err := os.WriteFile(passing, []byte("#!/bin/sh\nprintf '{\"decision\":\"allow\"}'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name      string
		bin       string
		cancelled bool
	}{
		{name: "the binary is missing", bin: filepath.Join(dir, "absent")},
		{name: "the binary fails", bin: failing},
		{name: "the context is cancelled", bin: passing, cancelled: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			if tc.cancelled {
				cancel()
			} else {
				defer cancel()
			}
			a := &approver{session: "api", bin: tc.bin, ask: runApprove}
			if a.allow(ctx, "Bash", "ls") {
				t.Fatal("a gated session allowed a tool call its approver did not answer")
			}
		})
	}
}

func TestAllowDeclinesWhenTheAnswerIsUnusable(t *testing.T) {
	cases := map[string]func(context.Context, string, []string) ([]byte, error){
		"the answer was not json": func(context.Context, string, []string) ([]byte, error) {
			return []byte("what"), nil
		},
		"the answer named no decision": func(context.Context, string, []string) ([]byte, error) {
			return []byte(`{}`), nil
		},
	}
	for name, ask := range cases {
		t.Run(name, func(t *testing.T) {
			a := &approver{session: "api", bin: "/opt/herrscher", ask: ask}
			if a.allow(context.Background(), "Bash", "ls") {
				t.Fatal("an unusable answer allowed a tool call in a gated session")
			}
		})
	}
	var nilApprover *approver
	if !nilApprover.allow(context.Background(), "Bash", "ls") {
		t.Fatal("an ungated session denied a tool call")
	}
}

func TestApprovalSubjectCoversBothSpellings(t *testing.T) {
	for _, m := range []string{"item/commandExecution/requestApproval", "execCommandApproval"} {
		req, ok := approvalSubject(parsedMessage(t, fmt.Sprintf(`{"method":%q,"params":{"command":"rm -rf /"}}`, m)))
		if !ok || req.tool != "Bash" || req.subject != "rm -rf /" {
			t.Fatalf("%s = (%+v, %v)", m, req, ok)
		}
	}
	for _, m := range []string{"item/fileChange/requestApproval", "applyPatchApproval"} {
		req, ok := approvalSubject(parsedMessage(t, fmt.Sprintf(`{"method":%q,"params":{"fileChanges":{"b.go":{},"a.go":{}}}}`, m)))
		if !ok || req.tool != "Write" || req.subject != "a.go b.go" {
			t.Fatalf("%s = (%+v, %v)", m, req, ok)
		}
	}
	if _, ok := approvalSubject(methodRequest(t, 1, "item/somethingNew/requestApproval")); ok {
		t.Fatal("an unknown method was claimed as known")
	}
}

func TestApprovalResponseDeclinesRatherThanCancelling(t *testing.T) {
	cases := []struct {
		name    string
		request string
		allow   bool
		want    string
	}{
		{name: "a refusal", request: `{"id":7}`, want: `{"id":7,"result":{"decision":"decline"}}`},
		{name: "an approval", request: `{"id":7}`, allow: true, want: `{"id":7,"result":{"decision":"accept"}}`},
		{name: "a request named by a text", request: `{"id":"req-7"}`, want: `{"id":"req-7","result":{"decision":"decline"}}`},
		{name: "a request with a null id", request: `{"id":null}`, want: `{"id":null,"result":{"decision":"decline"}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reply, err := json.Marshal(approvalResponse(parsedMessage(t, tc.request).id, tc.allow))
			if err != nil {
				t.Fatal(err)
			}
			if string(reply) != tc.want {
				t.Fatalf("reply = %s, want %s", reply, tc.want)
			}
		})
	}
}

func TestAnswerApprovalAlwaysReplies(t *testing.T) {
	var sent []approvalReply
	respond := collectReplies(&sent)
	a := &approver{session: "api", ask: func(context.Context, string, []string) ([]byte, error) {
		return []byte(`{"decision":"deny"}`), nil
	}}
	if err := answerApproval(context.Background(), methodRequest(t, 1, "item/somethingNew/requestApproval"), a, respond); err != nil {
		t.Fatal(err)
	}
	if err := answerApproval(context.Background(), parsedMessage(t, `{"id":2,"method":"item/commandExecution/requestApproval","params":{"command":"rm -rf /"}}`), a, respond); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 2 {
		t.Fatalf("sent %d replies, want 2", len(sent))
	}
	if got := sent[0].Result.Decision; got != "decline" {
		t.Fatalf("unknown method answered %v, want decline", got)
	}
	if got := sent[1].Result.Decision; got != "decline" {
		t.Fatalf("denied command answered %v, want decline", got)
	}
}

func TestApprovalPolicyFollowsTheGate(t *testing.T) {
	if got := approvalPolicy(true); got != "on-request" {
		t.Fatalf("gated policy = %q", got)
	}
	if got := approvalPolicy(false); got != "never" {
		t.Fatalf("ungated policy = %q", got)
	}
	if !strings.Contains(strings.Join(appServerArgv([]string{"codex"}, true, nil), " "), `approval_policy="on-request"`) {
		t.Fatal("a gated app-server was started with nothing to ask about")
	}
}

func TestWarnOneShotUngatedSpeaksOnlyWhenAPolicyExists(t *testing.T) {
	var buf bytes.Buffer
	warnOneShotUngated(nil, &buf)
	if buf.Len() != 0 {
		t.Fatalf("warned about a session that asked for nothing: %q", buf.String())
	}
	warnOneShotUngated(&approver{session: "api"}, &buf)
	if !strings.Contains(buf.String(), "ungated") || !strings.Contains(buf.String(), "api") {
		t.Fatalf("the warning names neither the session nor what happens to it: %q", buf.String())
	}
}

func TestDeclaresPerToolGating(t *testing.T) {
	for _, p := range plugin.Default.Backends() {
		if p.Manifest.Kind != "codex" {
			continue
		}
		if p.Manifest.Capabilities.Gate != contracts.GrainTool {
			t.Fatalf("gate = %q, want tool", p.Manifest.Capabilities.Gate)
		}
		return
	}
	t.Fatal("codex backend did not self-register into plugin.Default")
}

func TestReadTurnAnswersAnApprovalRequestMidTurn(t *testing.T) {
	lines := `{"id":9,"method":"item/commandExecution/requestApproval","params":{"turnId":"turn-1","command":"rm -rf /"}}
{"method":"turn/started","params":{"threadId":"t1","turn":{"id":"turn-1"}}}
{"method":"turn/completed","params":{"threadId":"t1","turn":{"id":"turn-1"}}}
`
	var sent []approvalReply
	a := &approver{session: "api", ask: func(context.Context, string, []string) ([]byte, error) {
		return []byte(`{"decision":"deny"}`), nil
	}}
	if _, err := readTurn(context.Background(), bufio.NewReader(strings.NewReader(lines)), turnScope{}, nil, a,
		collectReplies(&sent)); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 1 {
		t.Fatalf("sent %d replies to one request", len(sent))
	}
	if !sent[0].ID.matches(9) {
		t.Fatalf("answered on id %v, want the request's own 9", sent[0].ID.key)
	}
	if got := sent[0].Result.Decision; got != "decline" {
		t.Fatalf("decision = %v, want decline", got)
	}
}

func TestUnrecognisedRequestIsDeclinedInAGatedSession(t *testing.T) {
	for _, method := range []string{"item/somethingNew/requestApproval", "auth/loginCallback"} {
		var sent []approvalReply
		a := &approver{session: "api"}
		respond := collectReplies(&sent)
		if err := answerApproval(context.Background(), methodRequest(t, 1, method), a, respond); err != nil {
			t.Fatal(err)
		}
		if got := sent[0].Result.Decision; got != "decline" {
			t.Fatalf("%s answered %v, want decline", method, got)
		}
	}
}

func TestUnrecognisedRequestIsAcceptedWhenUngated(t *testing.T) {
	var sent []approvalReply
	respond := collectReplies(&sent)
	if err := answerApproval(context.Background(), methodRequest(t, 1, "item/somethingNew/requestApproval"), nil, respond); err != nil {
		t.Fatal(err)
	}
	if got := sent[0].Result.Decision; got != "accept" {
		t.Fatalf("ungated session answered %v, want accept", got)
	}
}

func TestAnswerApprovalWarnsOnceOnUnrecognisedApprovalRequest(t *testing.T) {
	cases := []struct {
		name   string
		method string
		want   bool
	}{
		{name: "renamed approval request", method: "item/somethingNew/requestApproval", want: true},
		{name: "legacy spelling", method: "someNewApproval", want: true},
		{name: "not an approval request", method: "auth/loginCallback", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var warned strings.Builder
			a := &approver{session: "api", warn: &warned}
			respond := func(approvalReply) error { return nil }
			if err := answerApproval(context.Background(), methodRequest(t, 1, tc.method), a, respond); err != nil {
				t.Fatal(err)
			}
			if err := answerApproval(context.Background(), methodRequest(t, 2, tc.method), a, respond); err != nil {
				t.Fatal(err)
			}
			got := strings.Contains(warned.String(), tc.method)
			if got != tc.want {
				t.Fatalf("warned=%v want=%v (%q)", got, tc.want, warned.String())
			}
			if tc.want && strings.Count(warned.String(), "\n") != 1 {
				t.Fatalf("want a single warning, got %q", warned.String())
			}
		})
	}
}

func TestUnrecognisedMethodWarnsOnlyOnceInATurnWithoutAnApprover(t *testing.T) {
	lines := `{"method":"turn/started","params":{"turn":{"id":"turn-1"}}}
{"id":1,"method":"item/nilReceiver/requestApproval","params":{"turnId":"turn-1"}}
{"id":2,"method":"item/nilReceiver/requestApproval","params":{"turnId":"turn-1"}}
{"id":3,"method":"item/nilReceiver/requestApproval","params":{"turnId":"turn-1"}}
{"method":"turn/completed","params":{"turn":{"id":"turn-1","status":"completed"}}}
`
	ctx := withAsker(context.Background(), answerWith(contracts.DecisionAllow, nil))
	var sent []approvalReply
	warnings := captureStderr(t, func() {
		if _, err := readTurn(ctx, bufio.NewReader(strings.NewReader(lines)), turnScope{}, nil, nil, collectReplies(&sent)); err != nil {
			t.Error(err)
		}
	})
	if len(sent) != 3 {
		t.Fatalf("answered %d of 3 requests", len(sent))
	}
	if got := strings.Count(warnings, "item/nilReceiver/requestApproval"); got != 1 {
		t.Fatalf("warned %d times for one method without an approver, want 1: %q", got, warnings)
	}
}

func TestUnrecognisedMethodWarnsOnlyOnceForAnApproverWithItsOwnWriter(t *testing.T) {
	var warned strings.Builder
	a := &approver{session: "api", warn: &warned}
	respond := func(approvalReply) error { return nil }
	for number := range 3 {
		msg := methodRequest(t, number+1, "item/ownWriter/requestApproval")
		if err := answerApproval(withAsker(context.Background(), answerWith(contracts.DecisionAllow, nil)), msg, a, respond); err != nil {
			t.Fatal(err)
		}
	}
	if got := strings.Count(warned.String(), "item/ownWriter/requestApproval"); got != 1 {
		t.Fatalf("warned %d times for one method, want 1: %q", got, warned.String())
	}
}

func TestAnswerApprovalReturnsRespondError(t *testing.T) {
	sentinel := errors.New("respond failed")
	a := &approver{session: "api", ask: func(context.Context, string, []string) ([]byte, error) {
		return []byte(`{"decision":"allow"}`), nil
	}}
	respond := func(approvalReply) error { return sentinel }
	if err := answerApproval(context.Background(), methodRequest(t, 1, "item/somethingNew/requestApproval"), a, respond); !errors.Is(err, sentinel) {
		t.Fatalf("err=%v, want the respond error", err)
	}
}

func TestWriteWarningLogsFailedWrite(_ *testing.T) {
	writeWarning(failingWriter{}, "herrscher: a warning nobody reads\n")
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("sink closed") }
