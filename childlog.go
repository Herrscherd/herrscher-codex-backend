package codex

import (
	"bytes"
	"log/slog"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
)

const (
	redactedText     = "[redacted]"
	minSecretLength  = 4
	childLineLimit   = 4 << 10
	secretNamePieces = `token|secret|passw|credential|api[_-]?key|auth|_key$|private`
)

type redactor struct {
	secrets  []string
	name     *regexp.Regexp
	shapes   []*regexp.Regexp
	excerpts *regexp.Regexp
}

func newRedactor(dir string, env map[string]string) redactor {
	made := redactor{
		name: regexp.MustCompile(`(?i)` + secretNamePieces),
		shapes: []*regexp.Regexp{
			regexp.MustCompile(`://[^/\s@]+@`),
			regexp.MustCompile(`(?i)\b(?:(?:set-)?cookie|(?:proxy-)?authorization)["']?\s*[:=].*`),
			regexp.MustCompile(`(?i)\bbearer\s+\S+`),
			regexp.MustCompile(`(?i)\bbasic\s+[A-Za-z0-9+/_-]{8,}=*`),
			regexp.MustCompile(`(?i)\b(?:sk|xai|gh[pousr]|github_pat|xox[abprs])[-_][A-Za-z0-9_-]{8,}`),
			regexp.MustCompile(`\b(?:AKIA|ASIA)[A-Z0-9]{16}\b`),
			regexp.MustCompile(`\bAIza[A-Za-z0-9_-]{20,}`),
			regexp.MustCompile(`(?i)[?&](?:key|sig|signature|code|auth|session|sid)=[^&\s"']+`),
			regexp.MustCompile(`(?i)--?[a-z-]*(?:token|secret|passw(?:or)?d|api-?key)\s+(?:"[^"]*"|'[^']*'|\S+)`),
			regexp.MustCompile(`(?i)\b(?:secret|passw(?:or)?d|api[_ -]?key)\s+is\s*:?\s*(?:"[^"]*"|'[^']*'|\S+)`),
			regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)+`),
			regexp.MustCompile(`\beyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_.-]+`),
			regexp.MustCompile(`(?i)[A-Za-z0-9_-]*(?:token|secret|passw|api[_-]?key)[A-Za-z0-9_-]*["']?\s*[=:]\s*(?:"[^"]*"|'[^']*'|\S+)`),
		},
		excerpts: regexp.MustCompile(`^\s*\d*\s*\|`),
	}
	for _, pair := range os.Environ() {
		key, value, _ := strings.Cut(pair, "=")
		made.learnNamed(key, value)
	}
	for key, value := range env {
		made.learnNamed(key, value)
	}
	made.learnConfig(dir, workspaceConfigRelative)
	made.learnConfig(codexHome(env), configFileName)
	slices.SortFunc(made.secrets, func(left, right string) int { return len(right) - len(left) })
	return made
}

func (r *redactor) learnNamed(key, value string) {
	if r.name.MatchString(key) {
		r.learn(value)
	}
}

func (r *redactor) learn(value string) {
	for _, line := range strings.Fields(value) {
		if len(line) >= minSecretLength {
			r.secrets = append(r.secrets, line)
		}
	}
}

func (r *redactor) learnConfig(dir, name string) {
	tables, err := readMCPTables(dir, name)
	if err != nil {
		return
	}
	for _, server := range tables.Servers {
		for _, group := range []string{"env", "http_headers"} {
			values, ok := server[group].(map[string]any)
			if !ok {
				continue
			}
			for key := range values {
				r.learn(textAt(values, key))
			}
		}
	}
}

func (r *redactor) clean(line string) string {
	if r.excerpts.MatchString(line) {
		return ""
	}
	for _, secret := range r.secrets {
		line = strings.ReplaceAll(line, secret, redactedText)
	}
	for _, shape := range r.shapes {
		line = shape.ReplaceAllString(line, redactedText)
	}
	return strings.TrimSpace(line)
}

func (r *redactor) cleanText(text string) string {
	var kept []string
	for line := range strings.Lines(text) {
		if cleaned := r.clean(line); cleaned != "" {
			kept = append(kept, cleaned)
		}
	}
	return strings.Join(kept, "\n")
}

type childLog struct {
	mu       sync.Mutex
	redact   redactor
	pending  []byte
	overlong bool
	kept     boundedBuffer
	log      *slog.Logger
}

func newChildLog(dir string, env map[string]string) *childLog {
	return &childLog{redact: newRedactor(dir, env), kept: boundedBuffer{limit: stderrCaptureLimit}, log: slog.Default()}
}

func (l *childLog) Write(data []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.pending = append(l.pending, data...)
	for {
		end := bytes.IndexByte(l.pending, '\n')
		if end < 0 {
			break
		}
		if !l.overlong {
			l.emit(string(l.pending[:end]))
		}
		l.overlong = false
		l.pending = l.pending[end+1:]
	}
	if len(l.pending) > childLineLimit {
		l.overlong = true
		l.pending = nil
	}
	return len(data), nil
}

func (l *childLog) emit(raw string) {
	line := l.redact.clean(raw)
	if line == "" || l.kept.dropped > 0 {
		return
	}
	if _, err := l.kept.Write([]byte(line + "\n")); err != nil {
		return
	}
	l.log.Warn("codex app-server", "stderr", line)
}

func (l *childLog) text() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.pending) > 0 && !l.overlong {
		l.emit(string(l.pending))
		l.pending = nil
	}
	return strings.TrimSpace(l.kept.String())
}
