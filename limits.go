package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

const (
	rateLimitsMethod      = "account/rateLimits/read"
	accountLimitID        = "codex"
	selfServeBusinessType = "self_serve_business_"
	fiveHourSpan          = 5 * time.Hour
	weekSpan              = 7 * 24 * time.Hour
	shortestMonthSpan     = 28 * 24 * time.Hour
	longestMonthSpan      = 31 * 24 * time.Hour
)

type rateLimitsParams struct {
	ExcludeResetCreditDetails bool `json:"excludeResetCreditDetails"`
}

type rateLimitsResponse struct {
	RateLimits rateLimitSnapshot            `json:"rateLimits"`
	ByLimitID  map[string]rateLimitSnapshot `json:"rateLimitsByLimitId"`
}

type rateLimitSnapshot struct {
	LimitID   string           `json:"limitId"`
	LimitName string           `json:"limitName"`
	PlanType  string           `json:"planType"`
	Primary   *rateLimitWindow `json:"primary"`
	Secondary *rateLimitWindow `json:"secondary"`
}

type rateLimitWindow struct {
	UsedPercent        float64 `json:"usedPercent"`
	WindowDurationMins int64   `json:"windowDurationMins"`
	ResetsAt           int64   `json:"resetsAt"`
}

func readLimits(ctx context.Context, access contracts.ProbeAccess) (contracts.LimitReport, error) {
	return probeTargetOf(access).limits(ctx)
}

func (t probeTarget) limits(ctx context.Context) (contracts.LimitReport, error) {
	var response rateLimitsResponse
	err := callAppServer(ctx, t.argv, t.env, func(session *rpcSession) error {
		raw, err := session.request(appServerCallID, rateLimitsMethod, rateLimitsParams{ExcludeResetCreditDetails: true})
		if err != nil {
			return err
		}
		if err := json.Unmarshal(raw, &response); err != nil {
			return fmt.Errorf("%w: decode %s: %w", contracts.ErrLimitsUnavailable, rateLimitsMethod, err)
		}
		return nil
	})
	if errors.Is(err, errCodexRPC) {
		return contracts.LimitReport{}, fmt.Errorf("%w: %w", contracts.ErrLimitsUnavailable, err)
	}
	if err != nil {
		return contracts.LimitReport{}, err
	}
	report := response.report()
	if report.Plan == "" && len(report.Limits) == 0 {
		return contracts.LimitReport{}, contracts.ErrLimitsUnavailable
	}
	return report, nil
}

func (r rateLimitsResponse) report() contracts.LimitReport {
	return contracts.LimitReport{Plan: planName(r.RateLimits.PlanType), Limits: r.limits()}
}

func planName(planType string) string {
	switch planType {
	case "", "unknown":
		return ""
	case "free":
		return "Free"
	case "go":
		return "Go"
	case "plus":
		return "Plus"
	case "pro":
		return "Pro"
	case "prolite":
		return "Pro Lite"
	case "promax":
		return "Pro Max"
	case "team", "business":
		return "Business"
	case "enterprise":
		return "Enterprise"
	case "edu":
		return "Edu"
	}
	if strings.HasPrefix(planType, selfServeBusinessType) {
		return "Business"
	}
	first, size := utf8.DecodeRuneInString(planType)
	return string(unicode.ToUpper(first)) + planType[size:]
}

func (r rateLimitsResponse) limits() []contracts.Limit {
	var limits []contracts.Limit
	for _, snapshot := range r.snapshots() {
		for _, window := range []*rateLimitWindow{snapshot.Primary, snapshot.Secondary} {
			if limit, known := window.limit(snapshot.scope()); known {
				limits = append(limits, limit)
			}
		}
	}
	return limits
}

func (r rateLimitsResponse) snapshots() []rateLimitSnapshot {
	if len(r.ByLimitID) == 0 {
		return []rateLimitSnapshot{r.RateLimits}
	}
	snapshots := make([]rateLimitSnapshot, 0, len(r.ByLimitID))
	for _, limitID := range slices.Sorted(maps.Keys(r.ByLimitID)) {
		snapshot := r.ByLimitID[limitID]
		if snapshot.LimitID == "" {
			snapshot.LimitID = limitID
		}
		snapshots = append(snapshots, snapshot)
	}
	return snapshots
}

func (s rateLimitSnapshot) scope() string {
	if s.LimitID == accountLimitID {
		return ""
	}
	return s.LimitID
}

func (w *rateLimitWindow) limit(scope string) (contracts.Limit, bool) {
	if w == nil {
		return contracts.Limit{}, false
	}
	span := time.Duration(w.WindowDurationMins) * time.Minute
	window, known := limitWindowOf(span)
	if !known {
		return contracts.Limit{}, false
	}
	limit := contracts.Limit{Window: window, Scope: scope, UsedPercent: min(max(w.UsedPercent, 0), fullyUsedPercent), Span: span}
	if w.ResetsAt > 0 {
		limit.ResetsAt = time.Unix(w.ResetsAt, 0)
	}
	return limit, true
}

func limitWindowOf(span time.Duration) (contracts.LimitWindow, bool) {
	switch {
	case span == fiveHourSpan:
		return contracts.LimitFiveHour, true
	case span == weekSpan:
		return contracts.LimitWeekly, true
	case span >= shortestMonthSpan && span <= longestMonthSpan:
		return contracts.LimitMonthly, true
	}
	return 0, false
}
