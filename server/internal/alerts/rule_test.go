package alerts

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/analytics"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

func f64(v float64) *float64 { return &v }
func i64(v int64) *int64     { return &v }

func base(trigger string) store.RuleInput {
	return store.RuleInput{Name: " errors ", TriggerType: trigger, DestinationIDs: []string{"dst_1"},
		Parameters: []store.RuleParameter{{Parameter: "error_rate", Enabled: true, Threshold: f64(5)}}}
}

// TestRuleValidationParity checks each rule of v3's validateRulePayload
// (dashboard/server/routes/alerts.ts) and the bounds v4 adds; the parity
// table in the T13.1 evidence lists the same cases.
func TestRuleValidationParity(t *testing.T) {
	for _, c := range []struct {
		name  string
		edit  func(*store.RuleInput)
		field string // "" when the rule is accepted
		check func(store.RuleInput) bool
	}{
		{"v3: name required", func(in *store.RuleInput) { in.Name = "  " }, "name", nil},
		{"v3: name trimmed", func(*store.RuleInput) {}, "", func(o store.RuleInput) bool { return o.Name == "errors" }},
		{"v3: trigger type", func(in *store.RuleInput) { in.TriggerType = "cron" }, "triggerType", nil},
		{"v3: at least one destination", func(in *store.RuleInput) { in.DestinationIDs = nil }, "destinationIds", nil},
		{"v3: unsupported parameter", func(in *store.RuleInput) { in.Parameters[0].Parameter = "cpu" }, "parameters[0].parameter", nil},
		{"v3: one parameter enabled", func(in *store.RuleInput) { in.Parameters[0].Enabled = false }, "parameters", nil},
		{"v3: threshold rule needs a threshold", func(in *store.RuleInput) { in.Parameters[0].Threshold = nil }, "parameters", nil},
		{"v3: match defaults to any", func(*store.RuleInput) {}, "", func(o store.RuleInput) bool { return o.ConditionOperator == store.ConditionAny }},
		{"v3: match any or all", func(in *store.RuleInput) { in.ConditionOperator = "most" }, "match", nil},
		{"v3: window defaults to 5", func(*store.RuleInput) {}, "", func(o store.RuleInput) bool { return o.SnapshotWindowMinutes == 5 }},
		{"v3: interval required", func(in *store.RuleInput) { in.TriggerType = store.TriggerInterval }, "interval", nil},
		{"v3: interval values", func(in *store.RuleInput) { in.TriggerType, in.Interval = store.TriggerInterval, "2h" }, "interval", nil},
		{"v3: interval accepted", func(in *store.RuleInput) { in.TriggerType, in.Interval = store.TriggerInterval, "12h" }, "", nil},
		{"v3: daily time defaults to 09:00", func(in *store.RuleInput) { in.TriggerType = store.TriggerDailySummary }, "",
			func(o store.RuleInput) bool { return o.ScheduleTimeUTC == "09:00" && o.SnapshotWindowMinutes == 1440 }},
		{"v3: daily time HH:mm", func(in *store.RuleInput) { in.TriggerType, in.ScheduleTimeUTC = store.TriggerDailySummary, "9:00" }, "scheduleTimeUtc", nil},
		{"v3: daily time 24:00 refused", func(in *store.RuleInput) { in.TriggerType, in.ScheduleTimeUTC = store.TriggerDailySummary, "24:00" }, "scheduleTimeUtc", nil},
		{"v3: daily window under an hour is a day", func(in *store.RuleInput) {
			in.TriggerType, in.SnapshotWindowMinutes = store.TriggerDailySummary, 30
		}, "", func(o store.RuleInput) bool { return o.SnapshotWindowMinutes == 1440 }},
		{"v3: daily window of 2 hours kept", func(in *store.RuleInput) {
			in.TriggerType, in.SnapshotWindowMinutes = store.TriggerDailySummary, 120
		}, "", func(o store.RuleInput) bool { return o.SnapshotWindowMinutes == 120 }},
		{"v4: name length", func(in *store.RuleInput) { in.Name = strings.Repeat("n", 257) }, "name", nil},
		{"v4: destination twice", func(in *store.RuleInput) { in.DestinationIDs = []string{"dst_1", "dst_1"} }, "destinationIds", nil},
		{"v4: parameter twice", func(in *store.RuleInput) { in.Parameters = append(in.Parameters, in.Parameters[0]) }, "parameters[1].parameter", nil},
		{"v4: limit 1 to 50", func(in *store.RuleInput) {
			in.Parameters = append(in.Parameters, store.RuleParameter{Parameter: "top_hosts", Enabled: true, Limit: i64(51)})
		}, "parameters[1].limit", nil},
		{"v4: list takes no threshold", func(in *store.RuleInput) {
			in.Parameters = append(in.Parameters, store.RuleParameter{Parameter: "top_hosts", Enabled: true, Threshold: f64(1)})
		}, "parameters[1].threshold", nil},
		{"v4: window at most a day", func(in *store.RuleInput) { in.SnapshotWindowMinutes = 1441 }, "windowMinutes", nil},
		{"v4: threshold rule drops an interval", func(in *store.RuleInput) { in.Interval, in.ScheduleTimeUTC = "5m", "10:00" }, "",
			func(o store.RuleInput) bool { return o.Interval == "" && o.ScheduleTimeUTC == "" }},
	} {
		t.Run(c.name, func(t *testing.T) {
			in := base(store.TriggerThreshold)
			c.edit(&in)
			out, err := Normalize(in)
			var fe *FieldError
			switch {
			case c.field == "" && err != nil:
				t.Fatalf("refused: %v", err)
			case c.field != "" && (!errors.As(err, &fe) || fe.Field != c.field):
				t.Fatalf("err = %v, want field %s", err, c.field)
			case c.check != nil && !c.check(out):
				t.Fatalf("normalized = %+v", out)
			}
		})
	}
	if len(Parameters) != 16 {
		t.Fatalf("%d parameters, v3 has 16", len(Parameters))
	}
}

// TestEvaluatorParity ports dashboard/server/alerts/metrics.test.ts and
// checks every one of the 16 parameters against a window whose figures
// are known.
func TestEvaluatorParity(t *testing.T) {
	window := 5 * time.Minute
	// v3: "includes parser ratio metrics when requested" — 12.34% and
	// 3.12% come from counters in v3; here from a window's records.
	s := analytics.NewSummary()
	for i := range 10000 {
		r := rec(200, 10)
		if i < 1234 {
			r.Format = "mystery"
		}
		s.Add(r)
	}
	s.Unreadable = 0
	rule := store.Rule{Parameters: []store.RuleParameter{
		{Parameter: "parser_unknown_ratio", Enabled: true, Threshold: f64(10)},
		{Parameter: "parser_error_ratio", Enabled: true, Threshold: f64(1)},
	}}
	ms := MeasureRule(rule, s, window)
	if v := *ms[0].Value; v < 12.339 || v > 12.341 {
		t.Fatalf("parser_unknown_ratio = %v, want 12.34", v)
	}
	if *ms[1].Value != 0 || *ms[1].Met {
		t.Fatalf("parser_error_ratio = %+v", ms[1])
	}
	// v3: "maps parser ratios in threshold selector" — both ratios are
	// threshold parameters; a rule over them breaches on either.
	if !Breached(rule, ms) {
		t.Fatal("parser_unknown_ratio over its threshold did not breach")
	}

	// Every parameter on one known window: 100 requests, 20 of them 503,
	// 10 of them 404, latencies 10 ms (90) and 1,000 ms (10), and 5 lines
	// that could not be read.
	w := analytics.NewSummary()
	for i := range 100 {
		status, d := int64(200), int64(10)
		switch {
		case i < 20:
			status = 503
		case i < 30:
			status = 404
		}
		if i >= 90 {
			d = 1000
		}
		r := rec(status, d)
		if i%2 == 0 {
			r.Host = "api.example.test"
		}
		w.Add(r)
	}
	w.Unreadable = 5
	all := store.Rule{ConditionOperator: store.ConditionAll}
	for _, p := range Parameters {
		all.Parameters = append(all.Parameters, store.RuleParameter{Parameter: p, Enabled: true, Limit: i64(2)})
	}
	got := map[string]Measure{}
	for _, m := range MeasureRule(all, w, window) {
		got[m.Parameter] = m
	}
	num := func(p string, want float64) {
		t.Helper()
		if m := got[p]; m.Value == nil || *m.Value < want-1e-9 || *m.Value > want+1e-9 {
			t.Errorf("%s = %+v, want %v", p, m, want)
		}
	}
	num("request_count", 100)
	num("request_rate", 100/300.0)
	num("error_rate", 30)
	num("response_time", 109)
	num("parser_unknown_ratio", 0)
	num("parser_error_ratio", 5/105.0*100)
	if d := got["response_time"].Detail; d["p95"] < 900 || d["p99"] < 900 || d["average"] != 109 {
		t.Errorf("response_time detail = %v", d)
	}
	list := func(p string, first string, n int) {
		t.Helper()
		m := got[p]
		if len(m.Items) != n || m.Items[0].Key != first {
			t.Errorf("%s = %+v, want %d entries starting %s", p, m.Items, n, first)
		}
	}
	list("top_status_codes", "200", 2)
	list("top_hosts", "api.example.test", 2)
	list("top_routers", "app@file", 1)
	list("top_services", "app@file", 1)
	list("top_routes", "/synthetic", 1)
	list("top_user_agents", "curl", 1)
	list("top_locations", analytics.Unknown, 1)
	for p, why := range map[string]string{"top_ips": ClientIPsNotStored, "top_client_ips": ClientIPsNotStored,
		"top_request_addresses": NotSummarized} {
		if got[p].Unavailable != why || got[p].Items != nil {
			t.Errorf("%s = %+v, want unavailable %s", p, got[p], why)
		}
	}
	if len(got) != 16 {
		t.Fatalf("measured %d parameters, want 16", len(got))
	}
	// v3 thresholdRuleBreached: value > threshold, any or all, and a
	// rule without thresholds never breaches.
	if Breached(all, MeasureRule(all, w, window)) {
		t.Error("a rule without thresholds breached")
	}
	thr := func(op string, a, b float64) bool {
		r := store.Rule{ConditionOperator: op, Parameters: []store.RuleParameter{
			{Parameter: "error_rate", Enabled: true, Threshold: f64(a)},
			{Parameter: "request_count", Enabled: true, Threshold: f64(b)},
			{Parameter: "response_time", Enabled: false, Threshold: f64(0)},
		}}
		return Breached(r, MeasureRule(r, w, window))
	}
	for _, c := range []struct {
		op   string
		a, b float64
		want bool
	}{
		{store.ConditionAny, 29, 500, true}, {store.ConditionAny, 30, 500, false}, {store.ConditionAll, 29, 500, false},
		{store.ConditionAll, 29, 99, true}, {store.ConditionAny, 30, 100, false},
	} {
		if got := thr(c.op, c.a, c.b); got != c.want {
			t.Errorf("%s error_rate>%v request_count>%v = %v, want %v", c.op, c.a, c.b, got, c.want)
		}
	}
	// No data: no value, not over any threshold.
	nd := MeasureRule(store.Rule{Parameters: []store.RuleParameter{{Parameter: "error_rate", Enabled: true, Threshold: f64(0)}}}, nil, window)
	if nd[0].Value != nil || nd[0].Met != nil || nd[0].Unavailable != NoData {
		t.Errorf("no data = %+v", nd[0])
	}
}
