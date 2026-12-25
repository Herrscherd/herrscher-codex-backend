package codex

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

const fakeAppServerScript = `read -r _; printf '{"id":1,"result":{}}\n'; read -r _; read -r _; printf '%s\n' "$@" > "$RECORD"; printf '{"id":2,"result":{"thread":{"id":"thread-1"}}}\n'; cat >/dev/null`

var (
	errNoRestart = errors.New("the test responder cannot restart its session")
	errNoWrite   = errors.New("the test stdin refuses writes")
)

func withAsker(ctx context.Context, asker contracts.ApprovalAsker) context.Context {
	return contracts.WithApprovalAsker(ctx, asker)
}

func answerWith(decision contracts.ApprovalDecision, seen *[]contracts.ApprovalRequest) contracts.ApprovalAsker {
	return func(_ context.Context, req contracts.ApprovalRequest) contracts.ApprovalAnswer {
		if seen != nil {
			*seen = append(*seen, req)
		}
		return contracts.ApprovalAnswer{ID: req.ID, Decision: decision, Reason: "test"}
	}
}

func subProcessMustNotRun(t *testing.T) func(context.Context, string, []string) ([]byte, error) {
	t.Helper()
	return func(context.Context, string, []string) ([]byte, error) {
		t.Error("the sub-process approver ran while the turn carried a daemon asker")
		return []byte(`{"decision":"allow"}`), nil
	}
}

func closeLogged(t *testing.T, closeSession func() error) {
	t.Helper()
	if err := closeSession(); err != nil {
		t.Logf("closing the fake app-server: %v", err)
	}
}

func collectReplies(sent *[]approvalReply) func(approvalReply) error {
	return func(reply approvalReply) error {
		*sent = append(*sent, reply)
		return nil
	}
}

func commandApprovalMsg(t *testing.T) serverMessage {
	t.Helper()
	return parsedMessage(t, `{"id":9,"method":"item/commandExecution/requestApproval","params":{"threadId":"t1","turnId":"turn-1","itemId":"item-1","command":"rm -rf /"}}`)
}

func methodRequest(t *testing.T, requestID int, method string) serverMessage {
	t.Helper()
	return parsedMessage(t, fmt.Sprintf(`{"id":%d,"method":%q}`, requestID, method))
}

func parsedMessage(t *testing.T, line string) serverMessage {
	t.Helper()
	message, err := parseServerMessage([]byte(line))
	if err != nil {
		t.Fatal(err)
	}
	return message
}

func onlyDecision(t *testing.T, sent []approvalReply) string {
	t.Helper()
	if len(sent) != 1 {
		t.Fatalf("sent %d replies, want 1", len(sent))
	}
	return sent[0].Result.Decision
}

func TestAskerAnswerDecidesTheTurn(t *testing.T) {
	cases := []struct {
		name     string
		decision contracts.ApprovalDecision
		want     string
	}{
		{name: "allow is accepted", decision: contracts.DecisionAllow, want: "accept"},
		{name: "deny is declined", decision: contracts.DecisionDeny, want: "decline"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var seen []contracts.ApprovalRequest
			var sent []approvalReply
			a := &approver{session: "api", ask: subProcessMustNotRun(t)}
			ctx := withAsker(context.Background(), answerWith(tc.decision, &seen))
			if err := answerApproval(ctx, commandApprovalMsg(t), a, collectReplies(&sent)); err != nil {
				t.Fatal(err)
			}
			if got := onlyDecision(t, sent); got != tc.want {
				t.Fatalf("decision = %q, want %q", got, tc.want)
			}
			if len(seen) != 1 || seen[0].Tool != "Bash" || seen[0].Subject != "rm -rf /" || seen[0].ID == "" {
				t.Fatalf("the asker saw %+v, want one Bash request on rm -rf / with an id", seen)
			}
		})
	}
}

func TestAskerAnswersTheRequestWithoutAnyApprover(t *testing.T) {
	var sent []approvalReply
	ctx := withAsker(context.Background(), answerWith(contracts.DecisionAllow, nil))
	if err := answerApproval(ctx, commandApprovalMsg(t), nil, collectReplies(&sent)); err != nil {
		t.Fatal(err)
	}
	if got := onlyDecision(t, sent); got != "accept" {
		t.Fatalf("decision = %q, want accept", got)
	}
}

func TestAskerFailuresDeclineTheTurn(t *testing.T) {
	cases := map[string]contracts.ApprovalAsker{
		"the answer names no decision": func(_ context.Context, req contracts.ApprovalRequest) contracts.ApprovalAnswer {
			return contracts.ApprovalAnswer{ID: req.ID}
		},
		"the answer names an unknown decision": func(_ context.Context, req contracts.ApprovalRequest) contracts.ApprovalAnswer {
			return contracts.ApprovalAnswer{ID: req.ID, Decision: "maybe"}
		},
		"the answer is for another request": func(context.Context, contracts.ApprovalRequest) contracts.ApprovalAnswer {
			return contracts.ApprovalAnswer{ID: "another", Decision: contracts.DecisionAllow}
		},
	}
	for name, asker := range cases {
		t.Run(name, func(t *testing.T) {
			var sent []approvalReply
			a := &approver{session: "api", ask: subProcessMustNotRun(t)}
			if err := answerApproval(withAsker(context.Background(), asker), commandApprovalMsg(t), a, collectReplies(&sent)); err != nil {
				t.Fatal(err)
			}
			if got := onlyDecision(t, sent); got != "decline" {
				t.Fatalf("decision = %q, want decline", got)
			}
		})
	}
}

func TestAskerIsNotTrustedOnceTheTurnEnds(t *testing.T) {
	t.Run("the turn already ended", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		asked := false
		asker := func(_ context.Context, req contracts.ApprovalRequest) contracts.ApprovalAnswer {
			asked = true
			return contracts.ApprovalAnswer{ID: req.ID, Decision: contracts.DecisionAllow}
		}
		var sent []approvalReply
		if err := answerApproval(withAsker(ctx, asker), commandApprovalMsg(t), nil, collectReplies(&sent)); err != nil {
			t.Fatal(err)
		}
		if asked {
			t.Fatal("the daemon was asked for a turn that had already ended")
		}
		if got := onlyDecision(t, sent); got != "decline" {
			t.Fatalf("decision = %q, want decline", got)
		}
	})
	t.Run("the turn ends while the daemon answers", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		asker := func(_ context.Context, req contracts.ApprovalRequest) contracts.ApprovalAnswer {
			cancel()
			return contracts.ApprovalAnswer{ID: req.ID, Decision: contracts.DecisionAllow}
		}
		var sent []approvalReply
		if err := answerApproval(withAsker(ctx, asker), commandApprovalMsg(t), nil, collectReplies(&sent)); err != nil {
			t.Fatal(err)
		}
		if got := onlyDecision(t, sent); got != "decline" {
			t.Fatalf("decision = %q, want decline", got)
		}
	})
}

func TestUnrecognisedRequestIsDeclinedWithWarningWhenAnAskerIsPresent(t *testing.T) {
	const method = "item/somethingNew/requestApproval"
	ctx := withAsker(context.Background(), answerWith(contracts.DecisionAllow, nil))
	var warned strings.Builder
	cases := map[string]*approver{
		"no approver":   nil,
		"with approver": {session: "api", warn: &warned},
	}
	for name, a := range cases {
		t.Run(name, func(t *testing.T) {
			var sent []approvalReply
			if err := answerApproval(ctx, methodRequest(t, 1, method), a, collectReplies(&sent)); err != nil {
				t.Fatal(err)
			}
			if got := onlyDecision(t, sent); got != "decline" {
				t.Fatalf("decision = %q, want decline", got)
			}
		})
	}
	if !strings.Contains(warned.String(), method) {
		t.Fatalf("no warning named %s: %q", method, warned.String())
	}
}

func captureStderr(t *testing.T, run func()) string {
	t.Helper()
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeLogged(t, read.Close) })
	saved := os.Stderr
	os.Stderr = write
	run()
	os.Stderr = saved
	if closeErr := write.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	out, err := io.ReadAll(read)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestUnrecognisedRequestWarnsWhenNoApproverAnswersForAnAsker(t *testing.T) {
	const method = "item/somethingNew/requestApproval"
	ctx := withAsker(context.Background(), answerWith(contracts.DecisionAllow, nil))
	var sent []approvalReply
	warnings := captureStderr(t, func() {
		if err := answerApproval(ctx, methodRequest(t, 1, method), nil, collectReplies(&sent)); err != nil {
			t.Error(err)
		}
	})
	if got := onlyDecision(t, sent); got != "decline" {
		t.Fatalf("decision = %q, want decline", got)
	}
	if !strings.Contains(warnings, method) {
		t.Fatalf("no warning named %s without an approver: %q", method, warnings)
	}
}

func TestApprovalIDIsStablePerRequest(t *testing.T) {
	request := func(requestID int) serverMessage {
		return parsedMessage(t, fmt.Sprintf(`{"id":%d,"method":"item/commandExecution/requestApproval","params":{"threadId":"t1","turnId":"turn-1","itemId":"item-1"}}`, requestID))
	}
	first, err := approvalID(request(9))
	if err != nil {
		t.Fatal(err)
	}
	again, err := approvalID(request(9))
	if err != nil {
		t.Fatal(err)
	}
	other, err := approvalID(request(10))
	if err != nil {
		t.Fatal(err)
	}
	if first != again || first == other {
		t.Fatalf("ids %q, %q and %q: a request keeps its id and two requests differ", first, again, other)
	}
}

func TestApprovalIDTellsTwoLargeNumbersApart(t *testing.T) {
	const largest = 9007199254740992
	seen := make(map[string]bool, 2)
	for number := largest; number <= largest+1; number++ {
		id, err := approvalID(methodRequest(t, number, methodApproveCommand))
		if err != nil {
			t.Fatal(err)
		}
		seen[id] = true
	}
	if len(seen) != 2 {
		t.Fatalf("approval ids = %v, want one per request", seen)
	}
}

func TestApprovalIDKeepsOnlyThePresentFields(t *testing.T) {
	id, err := approvalID(parsedMessage(t, `{"id":7,"method":"execCommandApproval","params":{"command":"ls"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if id != "execCommandApproval/7" {
		t.Fatalf("id = %q, want execCommandApproval/7", id)
	}
}

func TestNullRequestIdIsDeclinedWithoutAskingTheAsker(t *testing.T) {
	var seen []contracts.ApprovalRequest
	var sent []approvalReply
	ctx := withAsker(context.Background(), answerWith(contracts.DecisionAllow, &seen))
	msg := parsedMessage(t, `{"id":null,"method":"execCommandApproval","params":{"command":"rm -rf /"}}`)
	if err := answerApproval(ctx, msg, nil, collectReplies(&sent)); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 0 {
		t.Fatalf("the asker was called %d times for a request without id", len(seen))
	}
	if got := onlyDecision(t, sent); got != "decline" {
		t.Fatalf("decision = %q, want decline", got)
	}
}

func TestRequestFromAnotherThreadIsDeclinedWithoutAskingTheAsker(t *testing.T) {
	lines := `{"method":"turn/started","params":{"threadId":"t1","turn":{"id":"turn-1"}}}
{"id":9,"method":"item/commandExecution/requestApproval","params":{"threadId":"t2","turnId":"turn-2","itemId":"item-1","command":"rm -rf /"}}
{"method":"turn/completed","params":{"threadId":"t1","turn":{"id":"turn-1"}}}
`
	var seen []contracts.ApprovalRequest
	var sent []approvalReply
	ctx := withAsker(context.Background(), answerWith(contracts.DecisionAllow, &seen))
	if _, err := readTurn(ctx, bufio.NewReader(strings.NewReader(lines)), turnScope{threadID: "t1"}, nil, nil, collectReplies(&sent)); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 0 {
		t.Fatalf("the asker was called %d times for another thread", len(seen))
	}
	if got := onlyDecision(t, sent); got != "decline" {
		t.Fatalf("decision = %q, want decline", got)
	}
}

func TestRequestSentBeforeTheTurnIdIsKnownIsServedOnceLearned(t *testing.T) {
	lines := `{"id":9,"method":"item/commandExecution/requestApproval","params":{"threadId":"t1","turnId":"turn-1","itemId":"item-1","command":"ls"}}
{"id":7,"result":{"turn":{"id":"turn-1"}}}
{"method":"turn/started","params":{"threadId":"t1","turn":{"id":"turn-1"}}}
{"method":"turn/completed","params":{"threadId":"t1","turn":{"id":"turn-1"}}}
`
	var seen []contracts.ApprovalRequest
	var sent []approvalReply
	ctx := withAsker(context.Background(), answerWith(contracts.DecisionAllow, &seen))
	if _, err := readTurn(ctx, bufio.NewReader(strings.NewReader(lines)), turnScope{threadID: "t1", requestID: 7}, nil, nil, collectReplies(&sent)); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 {
		t.Fatalf("the asker was called %d times, want 1 once the turn id was learned", len(seen))
	}
	if got := onlyDecision(t, sent); got != "accept" {
		t.Fatalf("decision = %q, want accept", got)
	}
}

func TestAFileApprovalShowsEveryPathCodexNamed(t *testing.T) {
	const (
		started  = `{"method":"item/started","params":{"turnId":"turn-1","item":{"id":"item-1","type":"fileChange","changes":[%s]}}}`
		updated  = `{"method":"item/fileChange/patchUpdated","params":{"turnId":"turn-1","itemId":"item-1","changes":[%s]}}`
		request  = `{"id":9,"method":"item/fileChange/requestApproval","params":{"turnId":"turn-1","itemId":"item-1","fileChanges":{%s}}}`
		note     = `{"path":"/work/note.txt"}`
		other    = `{"path":"/work/other.txt"}`
		asked    = `"/work/asked.txt":{}`
		root     = `{"id":9,"method":"item/fileChange/requestApproval","params":{"turnId":"turn-1","itemId":"item-1","grantRoot":"/srv"}}`
		noChange = ""
	)
	for name, tc := range map[string]struct {
		lines []string
		want  string
	}{
		"a request that names another path":  {[]string{fmt.Sprintf(started, note), fmt.Sprintf(request, asked)}, "/work/asked.txt /work/note.txt"},
		"a request after an empty notice":    {[]string{fmt.Sprintf(started, noChange), fmt.Sprintf(request, asked)}, "/work/asked.txt"},
		"two notices of the same item":       {[]string{fmt.Sprintf(started, note), fmt.Sprintf(started, other), fmt.Sprintf(request, noChange)}, "/work/note.txt /work/other.txt"},
		"a patch updated after its start":    {[]string{fmt.Sprintf(started, note), fmt.Sprintf(updated, other), fmt.Sprintf(request, noChange)}, "/work/note.txt /work/other.txt"},
		"a request for a whole root":         {[]string{fmt.Sprintf(started, note), root}, "/srv /work/note.txt"},
		"the same path named more than once": {[]string{fmt.Sprintf(started, note), fmt.Sprintf(updated, note), fmt.Sprintf(request, noChange)}, "/work/note.txt"},
	} {
		t.Run(name, func(t *testing.T) {
			lines := slices.Concat([]string{`{"method":"turn/started","params":{"turn":{"id":"turn-1"}}}`}, tc.lines,
				[]string{`{"method":"turn/completed","params":{"turn":{"id":"turn-1"}}}`})
			var seen []contracts.ApprovalRequest
			var sent []approvalReply
			ctx := withAsker(t.Context(), answerWith(contracts.DecisionAllow, &seen))
			reader := bufio.NewReader(strings.NewReader(strings.Join(lines, "\n") + "\n"))
			if _, err := readTurn(ctx, reader, turnScope{}, nil, nil, collectReplies(&sent)); err != nil {
				t.Fatal(err)
			}
			if len(seen) != 1 || seen[0].Subject != tc.want {
				t.Fatalf("the asker saw %+v, want one request about %q", seen, tc.want)
			}
		})
	}
}

func TestParkedRequestOfAnotherTurnIsDeclinedWithoutAskingTheAsker(t *testing.T) {
	lines := `{"id":9,"method":"item/commandExecution/requestApproval","params":{"threadId":"t1","turnId":"turn-2","itemId":"item-1","command":"ls"}}
{"method":"turn/started","params":{"threadId":"t1","turn":{"id":"turn-1"}}}
{"method":"turn/completed","params":{"threadId":"t1","turn":{"id":"turn-1"}}}
`
	var seen []contracts.ApprovalRequest
	var sent []approvalReply
	ctx := withAsker(context.Background(), answerWith(contracts.DecisionAllow, &seen))
	if _, err := readTurn(ctx, bufio.NewReader(strings.NewReader(lines)), turnScope{threadID: "t1"}, nil, nil, collectReplies(&sent)); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 0 {
		t.Fatalf("the asker was called %d times for a request of another turn", len(seen))
	}
	if got := onlyDecision(t, sent); got != "decline" {
		t.Fatalf("decision = %q, want decline", got)
	}
}

func TestRequestsBeyondTheParkingBoundAreDeclinedWithoutAskingTheAsker(t *testing.T) {
	var lines []string
	for id := 1; id <= maxParkedRequests+1; id++ {
		lines = append(lines, fmt.Sprintf(`{"id":%d,"method":"item/commandExecution/requestApproval","params":{"threadId":"t1","turnId":"turn-1","itemId":"item-%d","command":"ls"}}`, id, id))
	}
	lines = append(lines,
		`{"method":"turn/started","params":{"threadId":"t1","turn":{"id":"turn-1"}}}`,
		`{"method":"turn/completed","params":{"threadId":"t1","turn":{"id":"turn-1"}}}`,
	)
	var seen []contracts.ApprovalRequest
	var sent []approvalReply
	ctx := withAsker(context.Background(), answerWith(contracts.DecisionAllow, &seen))
	if _, err := readTurn(ctx, bufio.NewReader(strings.NewReader(strings.Join(lines, "\n")+"\n")), turnScope{threadID: "t1"}, nil, nil, collectReplies(&sent)); err != nil {
		t.Fatal(err)
	}
	if len(seen) != maxParkedRequests {
		t.Fatalf("the asker was called %d times, want the %d parked requests", len(seen), maxParkedRequests)
	}
	if len(sent) != maxParkedRequests+1 {
		t.Fatalf("sent %d replies, want one per request (%d)", len(sent), maxParkedRequests+1)
	}
	if got := sent[0].Result.Decision; got != "decline" {
		t.Fatalf("the request beyond the bound got %v first, want decline before the parked ones are served", got)
	}
}

func TestTurnEndingWithoutItsIdDeclinesItsParkedRequests(t *testing.T) {
	lines := `{"id":9,"method":"item/commandExecution/requestApproval","params":{"threadId":"t1","turnId":"turn-1","itemId":"item-1","command":"ls"}}
{"method":"turn/completed","params":{"threadId":"t1","turn":{"id":"turn-1"}}}
`
	var seen []contracts.ApprovalRequest
	var sent []approvalReply
	ctx := withAsker(context.Background(), answerWith(contracts.DecisionAllow, &seen))
	if _, err := readTurn(ctx, bufio.NewReader(strings.NewReader(lines)), turnScope{threadID: "t1"}, nil, nil, collectReplies(&sent)); err == nil {
		t.Fatal("a turn that ends without its id should report the read failure")
	}
	if len(seen) != 0 {
		t.Fatalf("the asker was called %d times for a turn that never announced its id", len(seen))
	}
	if got := onlyDecision(t, sent); got != "decline" {
		t.Fatalf("decision = %q, want decline", got)
	}
}

func TestApprovalWithoutIdIsNotAnsweredNorAsked(t *testing.T) {
	lines := `{"method":"turn/started","params":{"threadId":"t1","turn":{"id":"turn-1"}}}
{"method":"item/commandExecution/requestApproval","params":{"threadId":"t1","turnId":"turn-1","itemId":"item-1","command":"rm -rf /"}}
{"method":"turn/completed","params":{"threadId":"t1","turn":{"id":"turn-1"}}}
`
	var seen []contracts.ApprovalRequest
	var sent []approvalReply
	ctx := withAsker(context.Background(), answerWith(contracts.DecisionAllow, &seen))
	if _, err := readTurn(ctx, bufio.NewReader(strings.NewReader(lines)), turnScope{threadID: "t1"}, nil, nil, collectReplies(&sent)); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 0 || len(sent) != 0 {
		t.Fatalf("a request without id reached the asker (%d) or got a reply (%d)", len(seen), len(sent))
	}
}

func TestReadTurnAnswersWithTheTurnAsker(t *testing.T) {
	lines := `{"method":"turn/started","params":{"threadId":"t1","turn":{"id":"turn-1"}}}
{"id":9,"method":"item/commandExecution/requestApproval","params":{"threadId":"t1","turnId":"turn-1","itemId":"item-1","command":"rm -rf /"}}
{"method":"turn/completed","params":{"threadId":"t1","turn":{"id":"turn-1"}}}
`
	var sent []approvalReply
	a := &approver{session: "api", ask: subProcessMustNotRun(t)}
	ctx := withAsker(context.Background(), answerWith(contracts.DecisionAllow, nil))
	if _, err := readTurn(ctx, bufio.NewReader(strings.NewReader(lines)), turnScope{}, nil, a, collectReplies(&sent)); err != nil {
		t.Fatal(err)
	}
	if got := onlyDecision(t, sent); got != "accept" {
		t.Fatalf("decision = %q, want accept", got)
	}
}

func launchRecorded(ctx context.Context, t *testing.T, approvals *approver) (string, *appSession) {
	t.Helper()
	record := filepath.Join(t.TempDir(), "argv")
	session, err := startAppSession(context.Background(), ctx, []string{"sh", "-c", fakeAppServerScript}, "", "", t.TempDir(), false, "", map[string]string{"RECORD": record}, approvals)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeLogged(t, session.Close) })
	argv, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	return string(argv), session
}

func TestAskerPresentAtLaunchStartsOnRequest(t *testing.T) {
	argv, session := launchRecorded(withAsker(context.Background(), answerWith(contracts.DecisionAllow, nil)), t, nil)
	if !strings.Contains(argv, `approval_policy="on-request"`) {
		t.Fatalf("launched with %q, want on-request", argv)
	}
	if session.approvalsIfGated == nil {
		t.Fatal("the session launched on-request keeps no approver to answer its requests")
	}
}

func TestNoAskerNoGateStartsNever(t *testing.T) {
	argv, session := launchRecorded(context.Background(), t, nil)
	if !strings.Contains(argv, `approval_policy="never"`) {
		t.Fatalf("launched with %q, want never", argv)
	}
	if session.approvalsIfGated != nil {
		t.Fatal("an ungated session kept an approver")
	}
}

func TestGatedEnvironmentStartsOnRequestWithoutAsker(t *testing.T) {
	gate := &approver{session: "api", ask: subProcessMustNotRun(t)}
	argv, session := launchRecorded(context.Background(), t, gate)
	if !strings.Contains(argv, `approval_policy="on-request"`) {
		t.Fatalf("launched with %q, want on-request", argv)
	}
	if session.approvalsIfGated != gate {
		t.Fatal("the session did not keep the environment gate")
	}
}

func TestOneShotRefusesAnAskerTurnWithoutRunningTheCommand(t *testing.T) {
	ran := false
	o := &oneShotResponder{run: func(context.Context, contracts.Prompt) (string, error) {
		ran = true
		return "ran", nil
	}}
	_, err := o.Respond(withAsker(context.Background(), answerWith(contracts.DecisionAllow, nil)), contracts.Prompt{}, nil)
	if !errors.Is(err, errUngatedSession) {
		t.Fatalf("err = %v, want errUngatedSession", err)
	}
	if ran {
		t.Fatal("the one-shot command ran for a turn that carried an asker")
	}
}

func TestOneShotRunsATurnWithoutAnAsker(t *testing.T) {
	o := &oneShotResponder{run: func(context.Context, contracts.Prompt) (string, error) {
		return "ran", nil
	}}
	text, err := o.Respond(context.Background(), contracts.Prompt{}, nil)
	if err != nil || text != "ran" {
		t.Fatalf("Respond = %q, %v; want ran, nil", text, err)
	}
}

func TestAskerTurnOnAnUngatedSessionIsRefused(t *testing.T) {
	r := &streamResponder{sess: newAppSession(brokenWriteCloser{err: errNoWrite}, strings.NewReader(""))}
	ctx := withAsker(context.Background(), answerWith(contracts.DecisionAllow, nil))
	if _, err := r.Respond(ctx, contracts.Prompt{}, nil); !errors.Is(err, errUngatedSession) {
		t.Fatalf("err = %v, want errUngatedSession", err)
	}
}

func TestAskerTurnOnAGatedSessionIsNotRefused(t *testing.T) {
	gated := newAppSession(brokenWriteCloser{err: errNoWrite}, strings.NewReader(""))
	gated.approvalsIfGated = &approver{session: "api"}
	r := &streamResponder{sess: gated, start: func(context.Context, string) (*appSession, error) {
		return nil, errNoRestart
	}}
	ctx := withAsker(context.Background(), answerWith(contracts.DecisionAllow, nil))
	if _, err := r.Respond(ctx, contracts.Prompt{}, nil); errors.Is(err, errUngatedSession) {
		t.Fatalf("a gated session refused its turn: %v", err)
	}
}

func TestGateSurvivesARestartOfTheSession(t *testing.T) {
	record := filepath.Join(t.TempDir(), "argv")
	r := &streamResponder{base: []string{"sh", "-c", fakeAppServerScript}, dir: t.TempDir(), env: map[string]string{"RECORD": record}}
	r.start = r.launchedWithin(context.Background())
	t.Cleanup(func() { closeLogged(t, r.Close) })
	if err := r.open(withAsker(context.Background(), answerWith(contracts.DecisionAllow, nil)), ""); err != nil {
		t.Fatal(err)
	}
	restarted, err := r.start(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeLogged(t, restarted.Close) })
	argv, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(argv), `approval_policy="on-request"`) {
		t.Fatalf("the restarted session launched with %q, want on-request", argv)
	}
}
