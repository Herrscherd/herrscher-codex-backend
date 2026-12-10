package codex

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

const (
	codexSessionsDir = "sessions"
	codexForkCopyGap = time.Second
)

func codexMarks() []string {
	return []string{`"session_meta"`, `"turn_context"`, `"token_count"`, `"thread_settings_applied"`}
}

func codexFastTiers() []string {
	return []string{"fast", "priority", "ultrafast"}
}

type transcriptFormat struct{}

func (transcriptFormat) Dir(profileDir string) (string, bool) {
	if profileDir == "" {
		return "", false
	}
	return filepath.Join(profileDir, codexSessionsDir), true
}

func (transcriptFormat) NewReader(string) contracts.TranscriptReader {
	return &transcriptReader{}
}

type transcriptReader struct {
	Session    string       `json:"session,omitempty"`
	Model      string       `json:"model,omitempty"`
	Fast       bool         `json:"fast,omitempty"`
	SawMeta    bool         `json:"sawMeta,omitempty"`
	Forking    bool         `json:"forking,omitempty"`
	ForkAnchor time.Time    `json:"forkAnchor,omitzero"`
	LastTotal  *codexTokens `json:"lastTotal,omitempty"`
	LastSeen   *codexTokens `json:"lastSeen,omitempty"`
}

type codexLine struct {
	Type      string       `json:"type"`
	Timestamp time.Time    `json:"timestamp"`
	Payload   codexPayload `json:"payload"`
}

type codexPayload struct {
	Type       string          `json:"type"`
	ID         string          `json:"id"`
	SessionID  string          `json:"session_id"`
	ForkedFrom string          `json:"forked_from_id"`
	Source     json.RawMessage `json:"source"`
	Model      string          `json:"model"`
	Info       *codexInfo      `json:"info"`
	Settings   *codexSettings  `json:"thread_settings"`
}

type codexSource struct {
	Subagent struct {
		Spawn struct {
			Parent string `json:"parent_thread_id"`
		} `json:"thread_spawn"`
	} `json:"subagent"`
}

type codexSettings struct {
	Tier string `json:"service_tier"`
}

type codexInfo struct {
	Last  *codexTokens `json:"last_token_usage"`
	Total *codexTokens `json:"total_token_usage"`
}

type codexTokens struct {
	Input      int64 `json:"input_tokens"`
	Cached     int64 `json:"cached_input_tokens"`
	CacheWrite int64 `json:"cache_write_input_tokens"`
	Output     int64 `json:"output_tokens"`
	Reasoning  int64 `json:"reasoning_output_tokens"`
	Total      int64 `json:"total_tokens"`
}

func (r *transcriptReader) Line(line []byte, emit func(contracts.TokenEvent)) {
	if !slices.ContainsFunc(codexMarks(), func(mark string) bool { return bytes.Contains(line, []byte(mark)) }) {
		return
	}
	var parsed codexLine
	if json.Unmarshal(line, &parsed) != nil {
		return
	}
	payload := parsed.Payload
	switch {
	case parsed.Type == "session_meta":
		r.meta(parsed)
	case parsed.Type == "turn_context":
		r.Model = payload.Model
	case payload.Type == "thread_settings_applied" && payload.Settings != nil:
		r.Fast = slices.Contains(codexFastTiers(), payload.Settings.Tier)
	case payload.Type == "token_count" && payload.Info != nil:
		r.count(parsed.Timestamp, *payload.Info, emit)
	}
}

func (r *transcriptReader) State() ([]byte, error) {
	return json.Marshal(r)
}

func (r *transcriptReader) Restore(state []byte) error {
	var restored transcriptReader
	if err := json.Unmarshal(state, &restored); err != nil {
		return fmt.Errorf("%w: %w", contracts.ErrTranscriptState, err)
	}
	*r = restored
	return nil
}

func (r *transcriptReader) meta(line codexLine) {
	if r.SawMeta {
		return
	}
	r.SawMeta = true
	r.Session = line.Payload.ID
	if r.Session == "" {
		r.Session = line.Payload.SessionID
	}
	if line.Payload.ForkedFrom != "" || spawnedBy(line.Payload.Source) != "" {
		r.Forking, r.ForkAnchor = true, line.Timestamp
	}
}

func spawnedBy(raw json.RawMessage) string {
	var source codexSource
	if json.Unmarshal(raw, &source) != nil {
		return ""
	}
	return source.Subagent.Spawn.Parent
}

func (r *transcriptReader) count(when time.Time, info codexInfo, emit func(contracts.TokenEvent)) {
	if r.Model == "" || when.IsZero() {
		return
	}
	if r.forkCopy(when) {
		if info.Total != nil {
			r.LastTotal = info.Total
		}
		return
	}
	previous := r.LastTotal
	if info.Total != nil {
		r.LastTotal = info.Total
	}
	last := info.Last
	switch {
	case last == nil || last.Input+last.Output == 0:
		r.LastSeen = nil
		return
	case info.Total != nil && previous != nil && *info.Total == *previous:
		return
	case info.Total == nil && r.LastSeen != nil && *last == *r.LastSeen:
		return
	}
	r.LastSeen = last
	emit(contracts.TokenEvent{
		At:          when,
		Session:     r.Session,
		Model:       r.Model,
		Fast:        r.Fast,
		In:          max(last.Input-last.Cached-last.CacheWrite, 0),
		Out:         last.Output,
		CacheRead:   last.Cached,
		CacheCreate: last.CacheWrite,
	})
}

func (r *transcriptReader) forkCopy(when time.Time) bool {
	if !r.Forking {
		return false
	}
	if when.Sub(r.ForkAnchor) < codexForkCopyGap {
		r.ForkAnchor = when
		return true
	}
	r.Forking, r.LastSeen = false, nil
	return false
}
