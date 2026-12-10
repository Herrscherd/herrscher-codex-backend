package codex

import (
	"errors"
	"path/filepath"
	"strconv"
	"testing"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

const (
	codexMeta    = `{"type":"session_meta","timestamp":"2026-11-08T10:00:00Z","payload":{"id":"c1"}}`
	codexFork    = `{"type":"session_meta","timestamp":"2026-11-08T10:00:00Z","payload":{"id":"c2","forked_from_id":"c1"}}`
	codexContext = `{"type":"turn_context","timestamp":"2026-11-08T10:00:00Z","payload":{"model":"gpt-5"}}`
)

func codexCount(at string, last, total int64) string {
	return `{"type":"event_msg","timestamp":"` + at + `","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":` +
		strconv.FormatInt(last, 10) + `,"cached_input_tokens":1,"output_tokens":1},"total_token_usage":{"input_tokens":` +
		strconv.FormatInt(total, 10) + `,"output_tokens":1}}}}`
}

func readCodex(reader contracts.TranscriptReader, lines ...string) []contracts.TokenEvent {
	var events []contracts.TokenEvent
	for _, line := range lines {
		reader.Line([]byte(line), func(event contracts.TokenEvent) { events = append(events, event) })
	}
	return events
}

func newCodexReader(t *testing.T) *transcriptReader {
	t.Helper()
	reader, ok := transcriptFormat{}.NewReader("").(*transcriptReader)
	if !ok {
		t.Fatal("NewReader did not return a codex transcript reader")
	}
	return reader
}

func TestCodexTranscriptSkipsRepeatedTotals(t *testing.T) {
	events := readCodex(newCodexReader(t), codexMeta, codexContext,
		codexCount("2026-11-08T10:01:00Z", 10, 10),
		codexCount("2026-11-08T10:01:01Z", 10, 10),
		codexCount("2026-11-08T10:02:00Z", 7, 17))
	if len(events) != 2 {
		t.Fatalf("events = %d, want 2", len(events))
	}
	if events[0].Session != "c1" || events[0].Model != "gpt-5" || events[0].In != 9 || events[0].CacheRead != 1 {
		t.Fatalf("first = %+v", events[0])
	}
}

func TestCodexTranscriptSkipsTheTurnsAForkCopies(t *testing.T) {
	events := readCodex(newCodexReader(t), codexFork, codexContext,
		codexCount("2026-11-08T10:00:00Z", 10, 10),
		codexCount("2026-11-08T10:00:00.5Z", 5, 15),
		codexCount("2026-11-08T10:05:00Z", 4, 19))
	if len(events) != 1 || events[0].In != 3 {
		t.Fatalf("events = %+v, want only the turn after the copy", events)
	}
}

func TestCodexTranscriptResumesFromItsStateBetweenScans(t *testing.T) {
	first := []string{codexMeta, codexContext, codexCount("2026-11-08T10:01:00Z", 10, 10)}
	second := []string{codexCount("2026-11-08T10:02:00Z", 7, 17), codexCount("2026-11-08T10:03:00Z", 2, 19)}
	whole := readCodex(newCodexReader(t), append(append([]string{}, first...), second...)...)

	before := newCodexReader(t)
	head := readCodex(before, first...)
	state, err := before.State()
	if err != nil {
		t.Fatal(err)
	}
	after := newCodexReader(t)
	if err := after.Restore(state); err != nil {
		t.Fatal(err)
	}
	tail := readCodex(after, second...)
	resumed := append(append([]contracts.TokenEvent{}, head...), tail...)
	if len(resumed) != len(whole) || len(whole) != 3 {
		t.Fatalf("resumed = %+v, whole = %+v", resumed, whole)
	}
	for index := range whole {
		if resumed[index] != whole[index] {
			t.Fatalf("event %d: resumed %+v, whole %+v", index, resumed[index], whole[index])
		}
	}
}

func TestCodexTranscriptRefusesACorruptState(t *testing.T) {
	reader := newCodexReader(t)
	if err := reader.Restore([]byte("{not json")); !errors.Is(err, contracts.ErrTranscriptState) {
		t.Fatalf("Restore = %v, want ErrTranscriptState", err)
	}
}

func TestCodexTranscriptDirUnderTheProfileRefusesAnEmptyProfile(t *testing.T) {
	if _, ok := (transcriptFormat{}).Dir(""); ok {
		t.Fatal("an empty profile directory yielded a transcript directory")
	}
	profile := filepath.Join(string(filepath.Separator), "accounts", "work")
	dir, ok := (transcriptFormat{}).Dir(profile)
	if !ok || dir != filepath.Join(profile, "sessions") {
		t.Fatalf("Dir = %q, %v, want the sessions folder of the profile", dir, ok)
	}
}
