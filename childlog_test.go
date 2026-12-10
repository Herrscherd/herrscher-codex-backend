package codex

import (
	"strings"
	"testing"
)

func TestFailedStartTellsWhyWithoutItsSecrets(t *testing.T) {
	logged := captureLog(t)
	dir := t.TempDir()
	writeCodexConfig(t, dir+"/"+codexDirName, "[mcp_servers.docs]\ncommand = \"docs\"\n[mcp_servers.docs.env]\nDOCS_PIN = \"pin-of-docs\"\n")
	script := `echo 'Error: invalid transport' >&2
echo 'loaded gateway-value and pin-of-docs' >&2
echo '  3 | DOCS_OTHER = "source excerpt"' >&2
echo 'Authorization: Bearer abcdef123' >&2
exit 1`
	env := map[string]string{envCodexHome: t.TempDir(), envGatewayToken: "gateway-value"}
	_, err := startAppSession(t.Context(), t.Context(), []string{"sh", "-c", script}, "", "", dir, false, "", env, nil)
	if err == nil {
		t.Fatal("a codex that exits at start was accepted")
	}
	for _, where := range []string{err.Error(), logged.String()} {
		if !strings.Contains(where, "invalid transport") {
			t.Fatalf("%q does not say why codex stopped", where)
		}
		for _, secret := range []string{"gateway-value", "pin-of-docs", "source excerpt", "abcdef123"} {
			if strings.Contains(where, secret) {
				t.Fatalf("%q holds the secret %q", where, secret)
			}
		}
	}
}

func TestChildLogDropsAnOverlongLineWhole(t *testing.T) {
	logged := captureLog(t)
	log := newChildLog(t.TempDir(), nil)
	for _, chunk := range []string{strings.Repeat("x", childLineLimit+1), "tail of the long line\n", "next line\n"} {
		if _, err := log.Write([]byte(chunk)); err != nil {
			t.Fatal(err)
		}
	}
	if got := log.text(); got != "next line" || strings.Contains(logged.String(), "tail of") {
		t.Fatalf("kept %q and logged %q, want the line after the overlong one only", got, logged.String())
	}
}

func TestOneShotFailureHidesItsSecrets(t *testing.T) {
	got := cleanStderr(t.TempDir(), map[string]string{envGatewayToken: "gateway-value", envCodexHome: t.TempDir()}, "refused gateway-value\n")
	if got != "refused "+redactedText {
		t.Fatalf("cleaned stderr = %q", got)
	}
}
