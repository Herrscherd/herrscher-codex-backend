package codex

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Herrscherd/herrscher-backend-kit/child"
	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/Herrscherd/herrscher-contracts/backend"
)

func TestRequestShapes(t *testing.T) {
	cases := []struct {
		name    string
		message any
		want    string
	}{
		{
			name:    "initialize",
			message: initializeRequest(1),
			want:    `{"id":1,"method":"initialize","params":{"clientInfo":{"name":"herrscher_codex_backend","title":"Herrscher Codex Backend","version":"0.1.0"}}}`,
		},
		{
			name:    "a new thread",
			message: threadStartRequest(2, "gpt-5.4", "/work", ""),
			want:    `{"id":2,"method":"thread/start","params":{"model":"gpt-5.4","cwd":"/work"}}`,
		},
		{
			name:    "a new thread on codex defaults",
			message: threadStartRequest(2, "", "", ""),
			want:    `{"id":2,"method":"thread/start","params":{}}`,
		},
		{
			name:    "a resumed thread",
			message: threadStartRequest(2, "gpt-5.4", "/work", "thread-1"),
			want:    `{"id":2,"method":"thread/resume","params":{"threadId":"thread-1","excludeTurns":true}}`,
		},
		{
			name:    "a turn",
			message: turnStartRequest(3, "thread-1", "hello", "gpt-5.4", "high"),
			want:    `{"id":3,"method":"turn/start","params":{"threadId":"thread-1","input":[{"type":"text","text":"hello"}],"model":"gpt-5.4","effort":"high"}}`,
		},
		{
			name:    "a turn on codex defaults",
			message: turnStartRequest(3, "thread-1", "hello", "", ""),
			want:    `{"id":3,"method":"turn/start","params":{"threadId":"thread-1","input":[{"type":"text","text":"hello"}]}}`,
		},
		{
			name:    "a compaction",
			message: compactStartRequest(4, "thread-1"),
			want:    `{"id":4,"method":"thread/compact/start","params":{"threadId":"thread-1"}}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := json.Marshal(tc.message)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Fatalf("request = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestASessionOpensInTheOrderCodexExpects(t *testing.T) {
	var written bytes.Buffer
	replies := strings.NewReader(`{"id":1,"result":{}}` + "\n" + `{"id":2,"result":{"thread":{"id":"thread-1"}}}` + "\n")
	session := newAppSession(nopWriteCloser{&written}, replies)
	if err := session.initialize(""); err != nil {
		t.Fatal(err)
	}
	const want = `{"id":1,"method":"initialize","params":{"clientInfo":{"name":"herrscher_codex_backend","title":"Herrscher Codex Backend","version":"0.1.0"}}}
{"method":"initialized","params":{}}
{"id":2,"method":"thread/start","params":{}}
`
	if written.String() != want || session.threadID != "thread-1" {
		t.Fatalf("thread = %q, written = %s, want thread-1 and %s", session.threadID, written.String(), want)
	}
}

func TestAppSessionSend(t *testing.T) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	replies := make(chan error, 1)
	go func() { replies <- replyOnce(inR, outW, "thread-1") }()
	s := newAppSession(inW, outR)
	s.threadID = "thread-1"
	tr, err := s.Send(context.Background(), "hi", nil)
	if err != nil || tr.Text != "ok" {
		t.Fatalf("turn=%+v err=%v", tr, err)
	}
	if err := <-replies; err != nil {
		t.Fatal(err)
	}
}

func TestAppSessionSendHonorsCanceledContext(t *testing.T) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	defer closeChecked(t, inR)
	defer closeChecked(t, outR)
	defer closeChecked(t, outW)
	s := newAppSession(inW, outR)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Send(ctx, "never send", nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("err=%v, want context.Canceled", err)
	}
}

func TestInitializeCtxAbortsOnCancel(t *testing.T) {
	inR, inW := io.Pipe()
	drained := make(chan error, 1)
	go func() {
		_, err := io.Copy(io.Discard, inR)
		drained <- err
	}()
	t.Cleanup(func() {
		closeChecked(t, inW)
		if err := <-drained; err != nil {
			t.Errorf("drain stdin: %v", err)
		}
	})
	stdoutR, stdoutW := io.Pipe()
	defer closeChecked(t, stdoutW)
	s := newAppSession(inW, stdoutR)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	done := make(chan error, 1)
	go func() { done <- s.initializeWithinTurn(ctx, "") }()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("initializeWithinTurn err = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("initializeWithinTurn did not honour a cancelled ctx")
	}
}

func TestAppSessionSendWaitsForItsReaderOnCancel(t *testing.T) {
	stdout := newBlockingReader()
	s := newAppSession(nopWriteCloser{io.Discard}, stdout)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := s.Send(ctx, "hi", nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err=%v, want context.DeadlineExceeded", err)
	}
	if !stdout.exited.Load() {
		t.Fatal("Send returned while its reader was still running")
	}
}

func TestAppSessionCloseClosesOnceAndReportsItsError(t *testing.T) {
	out := &countingCloser{Reader: strings.NewReader("")}
	s := newAppSession(nopWriteCloser{io.Discard}, out)
	first := s.Close()
	second := s.Close()
	if !errors.Is(first, errCloseFailed) || !errors.Is(second, errCloseFailed) {
		t.Fatalf("Close errors = %v, %v; want errCloseFailed twice", first, second)
	}
	if out.calls != 1 {
		t.Fatalf("underlying Close called %d times, want 1", out.calls)
	}
}

var errCloseFailed = errors.New("close failed")

type countingCloser struct {
	io.Reader

	calls int
}

func (c *countingCloser) Close() error {
	c.calls++
	return errCloseFailed
}

type blockingReader struct {
	closed    chan struct{}
	closeOnce sync.Once
	exited    atomic.Bool
}

func newBlockingReader() *blockingReader {
	return &blockingReader{closed: make(chan struct{})}
}

func (b *blockingReader) Read([]byte) (int, error) {
	<-b.closed
	b.exited.Store(true)
	return 0, io.ErrClosedPipe
}

func (b *blockingReader) Close() error {
	b.closeOnce.Do(func() { close(b.closed) })
	return nil
}

func TestRespondReopensTheThreadWhenTheServerDiesBeforeTheTurn(t *testing.T) {
	var resumed []string
	r := &streamResponder{}
	r.start = func(_ context.Context, resume string) (*appSession, error) {
		resumed = append(resumed, resume)
		if len(resumed) == 1 {
			s := newAppSession(nopWriteCloser{io.Discard}, strings.NewReader(""))
			s.threadID = "thread-1"
			return s, nil
		}
		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		replies := make(chan error, 1)
		go func() { replies <- replyOnce(inR, outW, "thread-2") }()
		t.Cleanup(func() {
			if err := <-replies; err != nil {
				t.Errorf("reply: %v", err)
			}
		})
		s := newAppSession(inW, outR)
		s.threadID = "thread-2"
		return s, nil
	}
	var events []backend.Event
	got, err := r.Respond(context.Background(), contracts.Prompt{Content: "hi"}, func(e backend.Event) { events = append(events, e) })
	if err != nil {
		t.Fatal(err)
	}
	if got != "ok" {
		t.Fatalf("text=%q want ok", got)
	}
	if strings.Join(resumed, ",") != ",thread-1" {
		t.Fatalf("starts resumed %q, want the first start then thread-1", resumed)
	}
	if len(events) == 0 || events[0].Kind != "reset" {
		t.Fatalf("events=%+v, want a leading reset", events)
	}
	if r.ResumeToken() != "thread-2" {
		t.Fatalf("token=%q want thread-2", r.ResumeToken())
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
}

func replyOnce(in io.Reader, out *io.PipeWriter, thread string) error {
	if _, err := bufio.NewReader(in).ReadBytes('\n'); err != nil {
		return out.Close()
	}
	_, err := io.WriteString(out, `{"method":"item/agentMessage/delta","params":{"threadId":"`+thread+`","delta":"ok"}}`+"\n"+`{"method":"turn/started","params":{"threadId":"`+thread+`","turn":{"id":"turn-1"}}}`+"\n"+`{"method":"turn/completed","params":{"threadId":"`+thread+`","turn":{"id":"turn-1","status":"completed"}}}`+"\n")
	return errors.Join(err, out.Close())
}

func closeChecked(t *testing.T, closer io.Closer) {
	t.Helper()
	if err := closer.Close(); err != nil {
		t.Errorf("close: %v", err)
	}
}

func TestStopProcessReportsAWaitFailureOtherThanAnExit(t *testing.T) {
	cmd := exec.CommandContext(context.Background(), "sh", "-c", "exit 0")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	session := &appSession{cmd: cmd}
	if err := session.stopProcess(); err == nil {
		t.Fatal("stopProcess hid a Wait failure that is not an exit status")
	}
}

func TestAHandshakeCodexRefusesGivesItsReason(t *testing.T) {
	const refused = `"error":{"message":"no rollout found"}}`
	for name, replies := range map[string]string{
		"the initialization": `{"id":1,` + refused,
		"the thread":         `{"id":1,"result":{}}` + "\n" + `{"id":2,` + refused,
	} {
		t.Run(name, func(t *testing.T) {
			session := newAppSession(nopWriteCloser{io.Discard}, strings.NewReader(replies+"\n"))
			err := session.initialize("thread-1")
			if !errors.Is(err, errCodexRPC) || !strings.Contains(err.Error(), "no rollout found") {
				t.Fatalf("err = %v, want the reason codex gave", err)
			}
		})
	}
}

func TestStopProcessIgnoresTheExitStatusOfTheChild(t *testing.T) {
	cmd := child.Command{Argv: []string{"sh", "-c", "exit 3"}}.Cmd(t.Context())
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	session := &appSession{cmd: cmd}
	if err := session.stopProcess(); err != nil {
		t.Fatalf("stopProcess = %v, want nil for a child stopped on Close", err)
	}
}

const (
	quietPeriod   = 100 * time.Millisecond
	writeDeadline = 5 * time.Second
)

type turnProbe struct {
	mu      sync.Mutex
	calls   int
	writes  chan struct{}
	release chan struct{}
	forward io.Writer
}

func (p *turnProbe) Write(data []byte) (int, error) {
	p.mu.Lock()
	p.calls++
	first := p.calls == 1
	p.mu.Unlock()
	p.writes <- struct{}{}
	if first {
		<-p.release
	}
	return p.forward.Write(data)
}

func (p *turnProbe) Close() error { return nil }

func serveTurns(in io.Reader, out *io.PipeWriter) error {
	reader := bufio.NewReader(in)
	for {
		if _, err := reader.ReadBytes('\n'); err != nil {
			return out.Close()
		}
		reply := `{"method":"item/agentMessage/delta","params":{"threadId":"thread-1","delta":"ok"}}` + "\n" +
			`{"method":"turn/started","params":{"threadId":"thread-1","turn":{"id":"turn-1"}}}` + "\n" + `{"method":"turn/completed","params":{"threadId":"thread-1","turn":{"id":"turn-1","status":"completed"}}}` + "\n"
		if _, err := io.WriteString(out, reply); err != nil {
			return errors.Join(err, out.Close())
		}
	}
}

func servedPipe(t *testing.T) (*io.PipeWriter, *io.PipeReader) {
	t.Helper()
	reqR, reqW := io.Pipe()
	outR, outW := io.Pipe()
	served := make(chan error, 1)
	go func() { served <- serveTurns(reqR, outW) }()
	t.Cleanup(func() {
		closeChecked(t, reqW)
		if err := <-served; err != nil {
			t.Errorf("serve turns: %v", err)
		}
	})
	return reqW, outR
}
