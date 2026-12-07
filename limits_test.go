package codex

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

func TestLimitsReadsThePlanWindowsUnderTheProfileHome(t *testing.T) {
	fake := installFakeCodex(t)
	fake.write(t, "ratelimits.json", `{"id":1,"result":{"rateLimits":{"limitId":"codex","primary":{"usedPercent":100,"windowDurationMins":43200,"resetsAt":1796083651},"secondary":null,"planType":"go","rateLimitReachedType":"rate_limit_reached"},"rateLimitsByLimitId":{"codex":{"limitId":"codex","limitName":null,"primary":{"usedPercent":100,"windowDurationMins":43200,"resetsAt":1796083651},"secondary":null}},"rateLimitResetCredits":{"availableCount":2,"credits":null}}}`)
	report, err := readLimits(t.Context(), fake.access("/profiles/work"))
	if err != nil {
		t.Fatal(err)
	}
	if report.Plan != "Go" {
		t.Fatalf("plan = %q, want Go", report.Plan)
	}
	want := []contracts.Limit{{Window: contracts.LimitMonthly, UsedPercent: 100, ResetsAt: time.Unix(1796083651, 0), Span: 30 * 24 * time.Hour}}
	if !slices.Equal(report.Limits, want) {
		t.Fatalf("limits = %+v, want %+v", report.Limits, want)
	}
	if calls := fake.read(t, "calls"); calls != "app-server --listen stdio://|CODEX_HOME=/profiles/work\n" {
		t.Fatalf("calls = %q, want one app-server under the profile home", calls)
	}
}

func TestLimitsScopesEveryBucketButTheAccountOne(t *testing.T) {
	fake := installFakeCodex(t)
	fake.write(t, "ratelimits.json", `{"id":1,"result":{"rateLimits":{},"rateLimitsByLimitId":{"codex":{"primary":{"usedPercent":12,"windowDurationMins":300},"secondary":{"usedPercent":130,"windowDurationMins":10080}},"codex_spark":{"limitId":"codex_spark","limitName":"Spark","primary":{"usedPercent":-4,"windowDurationMins":300}},"codex_other":{"limitId":"codex_other","primary":{"usedPercent":5,"windowDurationMins":60}}}}}`)
	report, err := readLimits(t.Context(), fake.access(""))
	if err != nil {
		t.Fatal(err)
	}
	want := []contracts.Limit{
		{Window: contracts.LimitFiveHour, UsedPercent: 12, Span: 5 * time.Hour},
		{Window: contracts.LimitWeekly, UsedPercent: 100, Span: 7 * 24 * time.Hour},
		{Window: contracts.LimitFiveHour, Scope: "codex_spark", UsedPercent: 0, Span: 5 * time.Hour},
	}
	if !slices.Equal(report.Limits, want) {
		t.Fatalf("limits = %+v, want %+v", report.Limits, want)
	}
}

func TestPlanWithoutQuotaIsAReportWithoutLimits(t *testing.T) {
	fake := installFakeCodex(t)
	fake.write(t, "ratelimits.json", `{"id":1,"result":{"rateLimits":{"limitId":"codex","primary":null,"secondary":null,"planType":"plus"}}}`)
	report, err := readLimits(t.Context(), fake.access(""))
	if err != nil {
		t.Fatalf("err = %v, want a report", err)
	}
	if report.Plan != "Plus" || len(report.Limits) != 0 {
		t.Fatalf("report = %+v, want plan Plus without limits", report)
	}
}

func TestPlanNameMapsTheVendorPlanTypes(t *testing.T) {
	tests := []struct {
		planType string
		want     string
	}{
		{"", ""},
		{"unknown", ""},
		{"free", "Free"},
		{"go", "Go"},
		{"plus", "Plus"},
		{"pro", "Pro"},
		{"prolite", "Pro Lite"},
		{"promax", "Pro Max"},
		{"team", "Business"},
		{"business", "Business"},
		{"self_serve_business_usage_based", "Business"},
		{"enterprise", "Enterprise"},
		{"edu", "Edu"},
		{"gold", "Gold"},
	}
	for _, tt := range tests {
		t.Run(tt.planType, func(t *testing.T) {
			if got := planName(tt.planType); got != tt.want {
				t.Fatalf("planName(%q) = %q, want %q", tt.planType, got, tt.want)
			}
		})
	}
}

func TestLimitsUnavailableWhenTheReadFails(t *testing.T) {
	tests := []struct {
		name     string
		response string
	}{
		{name: "refused", response: `{"id":1,"error":{"code":-32600,"message":"codex account authentication required to read rate limits"}}`},
		{name: "undecodable", response: `{"id":1,"result":"not a rate limits response"}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fake := installFakeCodex(t)
			fake.write(t, "ratelimits.json", test.response)
			_, err := readLimits(t.Context(), fake.access(""))
			if !errors.Is(err, contracts.ErrLimitsUnavailable) {
				t.Fatalf("err = %v, want ErrLimitsUnavailable", err)
			}
		})
	}
}

func TestLimitsUnavailableWhenNoWindowIsKnown(t *testing.T) {
	fake := installFakeCodex(t)
	fake.write(t, "ratelimits.json", `{"id":1,"result":{"rateLimits":{"limitId":"codex","primary":{"usedPercent":5,"windowDurationMins":60}}}}`)
	_, err := readLimits(t.Context(), fake.access(""))
	if !errors.Is(err, contracts.ErrLimitsUnavailable) {
		t.Fatalf("err = %v, want ErrLimitsUnavailable", err)
	}
}

func TestLimitsMissingBinaryIsAFailureNotAnAbsence(t *testing.T) {
	access := installFakeCodex(t).access("")
	access.Config.Settings["cmd"] = filepath.Join(t.TempDir(), "absent")
	_, err := readLimits(t.Context(), access)
	if err == nil || errors.Is(err, contracts.ErrLimitsUnavailable) {
		t.Fatalf("err = %v, want a start failure", err)
	}
}

func TestLimitWindowOfMonthBounds(t *testing.T) {
	day := 24 * time.Hour
	cases := []struct {
		span  time.Duration
		known bool
	}{
		{27 * day, false},
		{28 * day, true},
		{31 * day, true},
		{32 * day, false},
	}
	for _, c := range cases {
		window, known := limitWindowOf(c.span)
		if known != c.known || (known && window != contracts.LimitMonthly) {
			t.Errorf("limitWindowOf(%v) = %v, %v; want monthly %v", c.span, window, known, c.known)
		}
	}
}
