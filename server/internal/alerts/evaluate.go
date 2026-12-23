package alerts

import (
	"slices"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/analytics"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// Reasons a parameter has no value.
const (
	// NoData: the window has no summary, or no record carried the field.
	NoData = "no_data"
	// ClientIPsNotStored: summaries keep no client addresses (decision P4,
	// taken in T12.2), so the client IP lists are not available.
	ClientIPsNotStored = "client_ips_not_stored"
	// NotSummarized: summaries do not keep this field.
	NotSummarized = "not_summarized"
)

// Item is one entry of a list parameter.
type Item struct {
	Key   string `json:"key"`
	Count int64  `json:"count"`
}

// Measure is one parameter measured over one window.
type Measure struct {
	Parameter string `json:"parameter"`
	// Value is the measured number of a threshold parameter; nil when
	// the window had none.
	Value *float64 `json:"value"`
	// Threshold is the rule's threshold, nil when it has none.
	Threshold *float64 `json:"threshold"`
	// Met reports Value > Threshold; nil when either is missing.
	Met *bool `json:"met"`
	// Detail adds related figures, such as response time percentiles.
	Detail map[string]float64 `json:"detail,omitempty"`
	// Items is a list parameter's entries, largest first.
	Items []Item `json:"items,omitempty"`
	// Unavailable says why there is no value or list.
	Unavailable string `json:"unavailable,omitempty"`
}

// Measured is every enabled parameter of a rule over one window.
type Measured struct {
	WindowStart time.Time `json:"windowStart"`
	WindowEnd   time.Time `json:"windowEnd"`
	// Complete is false when input is missing for part of the window.
	Complete bool `json:"complete"`
	// HasData is false when no summary covers the window at all.
	HasData  bool      `json:"hasData"`
	Measures []Measure `json:"measures"`
}

// MeasureRule computes the rule's enabled parameters from sum, the merged
// summary of one agent over a window of the given length. sum is nil when
// the window has no data. The numbers follow v3's buildAggregatedMetrics,
// read from summaries instead of a log tail.
func MeasureRule(rule store.Rule, sum *analytics.Summary, window time.Duration) []Measure {
	var out []Measure
	for _, p := range rule.Parameters {
		if !p.Enabled {
			continue
		}
		m := Measure{Parameter: p.Parameter, Threshold: p.Threshold}
		if sum == nil {
			m.Unavailable = NoData
			out = append(out, m)
			continue
		}
		switch p.Parameter {
		case "request_count":
			m.Value = ptr(float64(sum.Requests))
		case "request_rate":
			if secs := window.Seconds(); secs > 0 {
				m.Value = ptr(float64(sum.Requests) / secs)
			}
		case "error_rate":
			// v3: answers of 400 or more out of every request, in percent.
			errs := sum.Errors4xx() + sum.Errors5xx()
			m.Value = ptr(ratio(errs, sum.Requests))
		case "response_time":
			// v3 compares the average; p95 and p99 come with it.
			if mean, ok := sum.Latency.Mean(); ok {
				m.Value = ptr(mean)
				m.Detail = map[string]float64{"average": mean}
				for _, q := range []struct {
					name string
					q    float64
				}{{"p95", 0.95}, {"p99", 0.99}} {
					if v, ok := sum.Latency.Quantile(q.q); ok {
						m.Detail[q.name] = v
					}
				}
			} else {
				m.Unavailable = NoData
			}
		case "parser_unknown_ratio":
			// Records in a format the agent could not name, out of every
			// line read. Summaries count each window by itself, so no
			// counter baseline is kept between runs as v3 did.
			unknown := sum.Formats["other"] + sum.Formats[analytics.NotAvailable]
			m.Value = ptr(ratio(unknown, sum.Requests+sum.Unreadable))
		case "parser_error_ratio":
			m.Value = ptr(ratio(sum.Unreadable, sum.Requests+sum.Unreadable))
		case "top_status_codes":
			m.Items = top(&sum.StatusCodes, ruleLimit(p))
		case "top_user_agents":
			m.Items = top(&sum.UserAgents, ruleLimit(p))
		case "top_routers":
			m.Items = top(&sum.Routers, ruleLimit(p))
		case "top_services":
			m.Items = top(&sum.Services, ruleLimit(p))
		case "top_hosts":
			m.Items = top(&sum.Hosts, ruleLimit(p))
		case "top_routes":
			m.Items = top(&sum.Paths, ruleLimit(p))
		case "top_locations":
			m.Items = top(&sum.Countries, ruleLimit(p))
		case "top_ips", "top_client_ips":
			m.Unavailable = ClientIPsNotStored
		case "top_request_addresses":
			m.Unavailable = NotSummarized
		}
		if m.Value == nil && m.Items == nil && m.Unavailable == "" && slices.Contains(ThresholdParameters, p.Parameter) {
			m.Unavailable = NoData
		}
		if m.Value != nil && m.Threshold != nil {
			m.Met = ptr(*m.Value > *m.Threshold)
		}
		out = append(out, m)
	}
	return out
}

// Breached is v3's thresholdRuleBreached: the enabled parameters with a
// threshold, all or any of them over it. A parameter without a value is
// not over it.
func Breached(rule store.Rule, ms []Measure) bool {
	var checks []bool
	for _, m := range ms {
		if m.Threshold == nil {
			continue
		}
		checks = append(checks, m.Met != nil && *m.Met)
	}
	if len(checks) == 0 {
		return false
	}
	if rule.ConditionOperator == store.ConditionAll {
		return !slices.Contains(checks, false)
	}
	return slices.Contains(checks, true)
}

// top returns the largest entries of a top list. The overflow is not an
// entry: it has no key.
func top(t *analytics.TopK, n int) []Item {
	out := []Item{}
	for _, e := range t.Sorted() {
		if len(out) == n {
			break
		}
		out = append(out, Item{Key: e.Key, Count: e.Requests})
	}
	return out
}

func ratio(n, d int64) float64 {
	if d <= 0 {
		return 0
	}
	return float64(n) / float64(d) * 100
}

func ptr[T any](v T) *T { return &v }
