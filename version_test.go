package codex

import (
	"testing"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

func TestProbeReportsTheVersionTheCLIPrints(t *testing.T) {
	fake := installFakeCodex(t)
	report := probe(t.Context(), fake.access(""))
	if report.State != contracts.HealthOK || report.Version != "0.9.1" {
		t.Fatalf("report = %+v, want OK with version 0.9.1", report)
	}
}

func TestProbeVersionIsEmptyWhenTheOutputHasNoNumber(t *testing.T) {
	fake := installFakeCodex(t)
	fake.write(t, "version", "something unexpected\n")
	report := probe(t.Context(), fake.access(""))
	if report.State != contracts.HealthOK || report.Version != "" {
		t.Fatalf("report = %+v, want OK with no version", report)
	}
}
