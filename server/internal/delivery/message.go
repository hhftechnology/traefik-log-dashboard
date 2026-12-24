package delivery

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Notification is what one send says, the same on every channel: v3's
// title, message and metadata (dashboard/server/alerts/notifications.ts).
type Notification struct {
	Title   string
	Message string
	// Metadata is the generic webhook's metadata object, written in v3's
	// key order; nil sends {}.
	Metadata Object
}

// The test message, as v3's POST /api/dashboard/alerts/webhooks/test sent
// it.
const (
	TestTitle   = "Test Notification"
	TestMessage = "This is a test notification from Traefik Log Dashboard alerts API."
	TestSource  = "dashboard-alerts-test"
)

// TestNotification is the message a destination test sends.
func TestNotification() Notification {
	return Notification{Title: TestTitle, Message: TestMessage, Metadata: Object{{"source", TestSource}}}
}

// eventPayload is the part of an alert event's payload (alerts.Payload,
// written by the scheduler) a notification needs. It is read here, not
// imported, because the alerts package depends on this one.
type eventPayload struct {
	RuleID      string    `json:"ruleId"`
	RuleName    string    `json:"ruleName"`
	TriggerType string    `json:"triggerType"`
	AgentID     string    `json:"agentId"`
	WindowStart time.Time `json:"windowStart"`
	WindowEnd   time.Time `json:"windowEnd"`
	Measures    []measure `json:"measures"`
}

type measure struct {
	Parameter string             `json:"parameter"`
	Value     *float64           `json:"value"`
	Detail    map[string]float64 `json:"detail"`
	Items     []item             `json:"items"`
}

type item struct {
	Key   string `json:"key"`
	Count int64  `json:"count"`
}

// AlertNotification turns an alert event into v3's notification: the
// title "🚨 <rule>", buildAlertMessage's text and the scheduler's
// metadata. agentName names the agent; "" falls back to its ID.
func AlertNotification(payload, ruleName, agentID, agentName string) (Notification, error) {
	var p eventPayload
	if err := json.Unmarshal([]byte(payload), &p); err != nil {
		return Notification{}, fmt.Errorf("read the alert event: %w", err)
	}
	if p.RuleName == "" {
		p.RuleName = ruleName
	}
	if p.AgentID == "" {
		p.AgentID = agentID
	}
	if agentName == "" {
		agentName = p.AgentID
	}
	metrics := v3Metrics(p.Measures)
	in := MessageInput{RuleName: p.RuleName, Metrics: metrics, AgentName: agentName, WindowEnd: p.WindowEnd}
	return Notification{
		Title:   "🚨 " + p.RuleName,
		Message: BuildAlertMessage(in),
		Metadata: Object{
			{"alert_rule_id", p.RuleID},
			{"alert_rule_name", p.RuleName},
			{"trigger_type", p.TriggerType},
			{"agent_id", p.AgentID},
			{"agent_name", agentName},
			{"window_start", isoTime(p.WindowStart)},
			{"window_end", isoTime(p.WindowEnd)},
			{"metrics", metrics},
		},
	}, nil
}

// v3Order is the order buildAggregatedMetrics adds its scalar metrics;
// the top lists follow in the rule's parameter order.
var v3Order = []string{"request_count", "request_rate", "error_rate", "parser_unknown_ratio", "parser_error_ratio", "response_time"}

// v3Lists names the fields of each top list's entries in v3.
var v3Lists = map[string][2]string{
	"top_ips":               {"ip", "count"},
	"top_client_ips":        {"ip", "count"},
	"top_locations":         {"country", "count"},
	"top_routes":            {"path", "count"},
	"top_status_codes":      {"status", "count"},
	"top_user_agents":       {"browser", "count"},
	"top_routers":           {"name", "requests"},
	"top_services":          {"name", "requests"},
	"top_hosts":             {"host", "count"},
	"top_request_addresses": {"addr", "count"},
}

// v3Metrics rebuilds v3's AggregatedAlertMetrics object from measures.
// A measure without a value or list is left out, as v3 left out what it
// did not compute. Differences from v3: routes carry no avgDuration and
// locations no city, which summaries do not keep.
func v3Metrics(ms []measure) Object {
	byName := map[string]measure{}
	for _, m := range ms {
		byName[m.Parameter] = m
	}
	var out Object
	for _, name := range v3Order {
		m, ok := byName[name]
		if !ok || m.Value == nil {
			continue
		}
		if name == "response_time" {
			out = append(out, Field{name, Object{
				{"average", *m.Value}, {"p95", detail(m, "p95")}, {"p99", detail(m, "p99")},
			}})
			continue
		}
		out = append(out, Field{name, *m.Value})
	}
	for _, m := range ms {
		names, ok := v3Lists[m.Parameter]
		if !ok || m.Items == nil {
			continue
		}
		list := make([]any, 0, len(m.Items))
		for _, it := range m.Items {
			var key any = it.Key
			if m.Parameter == "top_status_codes" {
				if n, err := strconv.ParseFloat(it.Key, 64); err == nil {
					key = n
				}
			}
			list = append(list, Object{{names[0], key}, {names[1], float64(it.Count)}})
		}
		out = append(out, Field{m.Parameter, list})
	}
	return out
}

func detail(m measure, k string) float64 {
	if v, ok := m.Detail[k]; ok {
		return v
	}
	return 0
}

// MessageInput is what BuildAlertMessage reads.
type MessageInput struct {
	RuleName  string
	Metrics   Object
	AgentName string
	WindowEnd time.Time
	// TopIPLimit is v3's limit on listed IPs (1 to 10, default 5).
	TopIPLimit int
}

// BuildAlertMessage is v3's buildAlertMessage: a line per section, in the
// same order and words. The time is written as en-US local time in UTC.
func BuildAlertMessage(in MessageInput) string {
	var lines []string
	add := func(s ...string) { lines = append(lines, s...) }
	add("Agent: "+in.AgentName, "🚨 "+in.RuleName, "Alert triggered at "+alertTimestamp(in.WindowEnd))
	num := func(k string) (float64, bool) {
		v, ok := in.Metrics.Get(k)
		f, isNum := v.(float64)
		return f, ok && isNum
	}
	if v, ok := num("request_count"); ok {
		add("📈 Total Requests", formatInteger(v))
	}
	if v, ok := num("error_rate"); ok {
		add("❌ Error Rate", toFixed2(v)+"%")
	}
	if v, ok := num("parser_unknown_ratio"); ok {
		add("🧩 Parser Unknown Ratio", toFixed2(v)+"%")
	}
	if v, ok := num("parser_error_ratio"); ok {
		add("⚠️ Parser Error Ratio", toFixed2(v)+"%")
	}
	if v, ok := in.Metrics.Get("response_time"); ok {
		if rt, isObj := v.(Object); isObj {
			f := func(k string) string {
				x, _ := rt.Get(k)
				n, _ := x.(float64)
				return strconv.FormatFloat(jsRound(n), 'f', -1, 64)
			}
			add("⏱️ Response Time", "Avg: "+f("average")+"ms", "P95: "+f("p95")+"ms", "P99: "+f("p99")+"ms")
		}
	}
	if ips := topIPs(in.Metrics); len(ips) > 0 {
		limit := in.TopIPLimit
		if limit == 0 {
			limit = 5
		}
		limit = max(1, min(10, limit))
		rows := ips[:min(limit, len(ips))]
		add(fmt.Sprintf("🔝 Top %d IPs", len(rows)))
		for _, row := range rows {
			ip, _ := row.Get("ip")
			c, _ := row.Get("count")
			n, _ := c.(float64)
			word := "requests"
			if n == 1 {
				word = "request"
			}
			add(fmt.Sprint(ip) + " - " + formatInteger(n) + " " + word)
		}
	}
	_, hasCount := num("request_count")
	if v, ok := num("request_rate"); ok && !hasCount {
		add("⚡ Request Rate", toFixed2(v)+" req/s")
	}
	handled := map[string]bool{"request_count": true, "error_rate": true, "parser_unknown_ratio": true,
		"parser_error_ratio": true, "response_time": true, "top_ips": true, "top_client_ips": true, "request_rate": true}
	for _, f := range in.Metrics {
		if handled[f.Key] || f.Value == nil {
			continue
		}
		add(f.Key + ": " + formatMetricValue(f.Key, f.Value))
	}
	return strings.Join(lines, "\n")
}

func topIPs(m Object) []Object {
	for _, k := range []string{"top_ips", "top_client_ips"} {
		v, _ := m.Get(k)
		list, _ := v.([]any)
		if len(list) == 0 {
			continue
		}
		out := make([]Object, 0, len(list))
		for _, e := range list {
			if o, ok := e.(Object); ok {
				out = append(out, o)
			}
		}
		return out
	}
	return nil
}

// formatMetricValue is v3's: ratios as percent, the rate per second,
// times in milliseconds, other numbers as they are, anything else as JSON.
func formatMetricValue(key string, v any) string {
	switch x := v.(type) {
	case float64:
		switch key {
		case "error_rate", "parser_unknown_ratio", "parser_error_ratio":
			return toFixed2(x) + "%"
		case "request_rate":
			return toFixed2(x) + " req/s"
		case "response_time":
			return toFixed2(x) + " ms"
		}
		return jsNumber(x)
	case string:
		return x
	}
	var b bytes.Buffer
	writeJS(&b, v)
	return b.String()
}

// alertTimestamp is v3's toLocaleString('en-US') of the window end, in
// UTC: "2/7/2026, 3:37:07 AM".
func alertTimestamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format("1/2/2006, 3:04:05 PM")
}

// isoTime is JavaScript's toISOString: UTC with milliseconds.
func isoTime(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}

// formatInteger is Intl.NumberFormat('en-US', {maximumFractionDigits: 0}).
func formatInteger(v float64) string {
	s := strconv.FormatFloat(math.Round(math.Abs(v)), 'f', 0, 64)
	var b strings.Builder
	if v < 0 && math.Round(math.Abs(v)) != 0 {
		b.WriteByte('-')
	}
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	return b.String()
}

// toFixed2 is JavaScript's toFixed(2), which rounds the exact binary value.
func toFixed2(v float64) string { return strconv.FormatFloat(v, 'f', 2, 64) }

// jsRound is JavaScript's Math.round: halves round up.
func jsRound(v float64) float64 { return math.Floor(v + 0.5) }

// jsNumber is JavaScript's Number to string.
func jsNumber(v float64) string {
	switch {
	case math.IsNaN(v) || math.IsInf(v, 0):
		return "null"
	case v == 0:
		return "0"
	}
	if a := math.Abs(v); a >= 1e21 || a < 1e-6 {
		s := strconv.FormatFloat(v, 'e', -1, 64)
		mant, exp, _ := strings.Cut(s, "e")
		sign := exp[0]
		exp = strings.TrimLeft(exp[1:], "0")
		return mant + "e" + string(sign) + exp
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

// Field is one key of an Object.
type Field struct {
	Key   string
	Value any
}

// Object is a JSON object that keeps its keys in order, so a payload is
// written byte for byte as v3's JSON.stringify wrote it.
type Object []Field

// Get returns the value of key.
func (o Object) Get(key string) (any, bool) {
	for _, f := range o {
		if f.Key == key {
			return f.Value, true
		}
	}
	return nil, false
}

// MarshalJSON writes o as JSON.stringify would.
func (o Object) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	writeJS(&b, o)
	return b.Bytes(), nil
}

// writeJS writes v as JSON.stringify does: keys in order, no HTML
// escaping, numbers as JavaScript prints them.
func writeJS(b *bytes.Buffer, v any) {
	switch x := v.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		b.WriteString(strconv.FormatBool(x))
	case float64:
		b.WriteString(jsNumber(x))
	case int:
		b.WriteString(strconv.Itoa(x))
	case int64:
		b.WriteString(strconv.FormatInt(x, 10))
	case string:
		writeJSString(b, x)
	case Object:
		b.WriteByte('{')
		for i, f := range x {
			if i > 0 {
				b.WriteByte(',')
			}
			writeJSString(b, f.Key)
			b.WriteByte(':')
			writeJS(b, f.Value)
		}
		b.WriteByte('}')
	case []any:
		b.WriteByte('[')
		for i, e := range x {
			if i > 0 {
				b.WriteByte(',')
			}
			writeJS(b, e)
		}
		b.WriteByte(']')
	default:
		j, err := json.Marshal(x)
		if err != nil {
			b.WriteString("null")
			return
		}
		b.Write(j)
	}
}

func writeJSString(b *bytes.Buffer, s string) {
	b.WriteByte('"')
	for len(s) > 0 {
		r, size := utf8.DecodeRuneInString(s)
		s = s[size:]
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 {
				fmt.Fprintf(b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
}
