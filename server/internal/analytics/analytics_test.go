package analytics

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

// exactRank is the nearest-rank percentile of values, v3's method.
func exactRank(sorted []int64, q float64) int64 {
	i := max(int(math.Ceil(q*float64(len(sorted))))-1, 0)
	return sorted[i]
}

// TestPercentileFromMergedHistogramWithinError: percentiles read from a
// histogram merged from ten parts stay within RelativeError of the exact
// nearest-rank percentile of all values.
func TestPercentileFromMergedHistogramWithinError(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 9))
	worst := map[float64]float64{}
	for round := range 40 {
		parts := make([]Histogram, 10)
		var all []int64
		n := 500 + r.IntN(20_000)
		for range n {
			// Log-normal around 80 ms with a long tail.
			v := int64(math.Exp(r.NormFloat64()*1.2 + math.Log(80)))
			all = append(all, v)
			parts[r.IntN(len(parts))].Add(v)
		}
		var merged Histogram
		for i := range parts {
			merged.Merge(&parts[i])
		}
		slices.Sort(all)
		for _, q := range []float64{0.50, 0.95, 0.99} {
			got, ok := merged.Quantile(q)
			want := exactRank(all, q)
			if !ok {
				t.Fatalf("round %d: no p%.0f", round, q*100)
			}
			if want == 0 {
				if got != 0 {
					t.Fatalf("round %d p%.0f = %v, want 0", round, q*100, got)
				}
				continue
			}
			rel := math.Abs(got-float64(want)) / float64(want)
			worst[q] = max(worst[q], rel)
			if rel > RelativeError+1e-9 {
				t.Fatalf("round %d p%.0f = %.3f, exact %d, relative error %.4f > %.2f", round, q*100, got, want, rel, RelativeError)
			}
		}
	}
	t.Logf("worst relative error: p50 %.4f%%, p95 %.4f%%, p99 %.4f%%", worst[0.50]*100, worst[0.95]*100, worst[0.99]*100)
}

// TestNoAveragedPercentiles: the p95 of two merged buckets is the p95 of
// all their requests, not the mean of each bucket's p95.
func TestNoAveragedPercentiles(t *testing.T) {
	fast, slow := NewSummary(), NewSummary()
	for range 100 {
		fast.Add(rec("a", "r", "/", 200, 10))
		slow.Add(rec("a", "r", "/", 200, 1000))
	}
	fp, _ := fast.Latency.Quantile(0.95)
	sp, _ := slow.Latency.Quantile(0.95)
	merged := fast.Clone()
	merged.Merge(slow)
	got, _ := merged.Latency.Quantile(0.95)
	if averaged := (fp + sp) / 2; math.Abs(got-averaged) < 1 {
		t.Fatalf("merged p95 %.1f equals the average of the parts' p95", got)
	}
	if math.Abs(got-1000)/1000 > RelativeError {
		t.Fatalf("merged p95 = %.1f, want 1000 within %.0f%%", got, RelativeError*100)
	}
	if mean, _ := merged.Latency.Mean(); mean != 505 {
		t.Fatalf("merged mean = %v, want the exact 505", mean)
	}
}

// recordJSON builds an agent record in the contract's shape.
func recordJSON(fields map[string]any) json.RawMessage {
	base := map[string]any{
		"format": "json", "timestamp": "2026-01-02T03:04:05.000Z", "clientHost": nil, "clientAddr": nil,
		"clientPort": nil, "clientUsername": nil, "requestMethod": "GET", "requestScheme": "https",
		"requestProtocol": "HTTP/2.0", "requestHost": "example.test", "requestPort": 443, "requestAddr": "example.test",
		"requestPath": "/", "downstreamStatus": 200, "originStatus": 200, "durationMs": 12, "originDurationMs": 10,
		"overheadMs": 2, "requestContentBytes": 0, "originContentBytes": 512, "downstreamContentBytes": 512,
		"requestCount": 1, "retryAttempts": 0, "entryPointName": "websecure", "routerName": "web@docker",
		"serviceName": "web@docker", "serviceUrl": "http://10.0.0.5:8080", "serviceAddr": "10.0.0.5:8080",
		"headers": map[string]any{},
	}
	for k, v := range fields {
		base[k] = v
	}
	b, err := json.Marshal(base)
	if err != nil {
		panic(err)
	}
	return b
}

// TestServiceNamesFromRecords: service and router names are the ones in
// the records, whatever provider suffix they carry (#31, #7); none is
// hard-coded.
func TestServiceNamesFromRecords(t *testing.T) {
	s := NewSummary()
	for _, name := range []string{"my-own-backend@docker", "api@file", "billing-svc@kubernetescrd", "api@file"} {
		r, err := ParseRecord(recordJSON(map[string]any{"serviceName": name, "routerName": "r-" + name}))
		if err != nil {
			t.Fatal(err)
		}
		s.Add(r)
	}
	want := map[string]int64{"my-own-backend@docker": 1, "api@file": 2, "billing-svc@kubernetescrd": 1}
	if fmt.Sprint(s.Services.Items) != fmt.Sprint(want) {
		t.Fatalf("services = %v, want %v", s.Services.Items, want)
	}
	if s.Routers.Items["r-api@file"] != 2 {
		t.Fatalf("routers = %v", s.Routers.Items)
	}
}

// TestDimensionsNotAvailableNotEmpty: a common log line carries no router
// or service; the summary counts it under not_available, never under an
// empty name, so the top lists are not empty (discussion #68).
func TestDimensionsNotAvailableNotEmpty(t *testing.T) {
	r, err := ParseRecord(recordJSON(map[string]any{"format": "common", "routerName": nil, "serviceName": nil,
		"entryPointName": nil, "durationMs": nil, "originDurationMs": nil}))
	if err != nil {
		t.Fatal(err)
	}
	s := NewSummary()
	s.Add(r)
	for name, d := range map[string]*TopK{"routers": &s.Routers, "services": &s.Services, "entryPoints": &s.EntryPoints} {
		if d.Items[NotAvailable] != 1 || d.Items[""] != 0 {
			t.Errorf("%s = %v, want one not_available", name, d.Items)
		}
	}
	if s.Hosts.Items["example.test"] != 1 || s.Formats["common"] != 1 {
		t.Errorf("hosts %v formats %v", s.Hosts.Items, s.Formats)
	}
	if s.Latency.Count != 0 {
		t.Errorf("a record without a duration counted a latency")
	}
}

// TestUserAgentFamilies: User-Agent headers become family names, not one
// entry per string and not Unknown for all of them (#81).
func TestUserAgentFamilies(t *testing.T) {
	cases := map[string]string{
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36":                         "Chrome",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 Edg/131.0":               "Edge",
		"Mozilla/5.0 (X11; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0":                                                                  "Firefox",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Mobile/15E148 Safari/604.1": "Safari",
		"Mozilla/5.0 (Linux; Android 14) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Mobile Safari/537.36 OPR/86.0":                   "Opera",
		"curl/8.11.0":            "curl",
		"Wget/1.24.5":            "Wget",
		"Go-http-client/2.0":     "Go HTTP client",
		"python-requests/2.32.3": "Python Requests",
		"Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)": "Googlebot",
		"Mozilla/5.0 (compatible; SomeNewCrawler/1.0)":                             "Other bot",
		"kube-probe/1.31":                    "Kubernetes probe",
		"HomeAssistant/2024.12 aiohttp/3.11": "Python aiohttp",
		"Uptime-Kuma/1.23.16":                "Uptime-Kuma",
		"Mozilla/5.0 (Unknown OS)":           "Other",
		"":                                   NotAvailable,
	}
	for ua, want := range cases {
		if got := UserAgentFamily(ua); got != want {
			t.Errorf("%q = %q, want %q", ua, got, want)
		}
	}
	r, err := ParseRecord(recordJSON(map[string]any{"headers": map[string]any{"request": map[string]string{"user-agent": "curl/8.0"}}}))
	if err != nil || r.UserAgent != "curl" {
		t.Fatalf("lower-case header = %q, %v", r.UserAgent, err)
	}
	r, _ = ParseRecord(recordJSON(nil))
	s := NewSummary()
	s.Add(r)
	if s.UserAgents.Items[NotAvailable] != 1 {
		t.Fatalf("record without the header = %v", s.UserAgents.Items)
	}
}

// TestNoRawIPInDefaultSummaries: a stored summary holds no client address,
// query string or header value from the records it counts.
func TestNoRawIPInDefaultSummaries(t *testing.T) {
	s := NewSummary()
	for _, f := range []map[string]any{
		{"clientHost": "192.0.2.10", "clientAddr": "192.0.2.10:51234", "clientPort": 51234,
			"requestPath": "/login?token=s3cr3t-value&user=alice",
			"headers": map[string]any{"request": map[string]string{
				"User-Agent":      "Mozilla/5.0 (X11; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0 private-build-7781",
				"X-Forwarded-For": "198.51.100.23", "Authorization": "Bearer abc.def.ghi", "Cookie": "sid=zzz",
			}}},
		{"clientHost": "2001:db8::77", "clientAddr": "[2001:db8::77]:443", "clientUsername": "alice",
			"requestPath": "/api#fragment-xyz"},
	} {
		r, err := ParseRecord(recordJSON(f))
		if err != nil {
			t.Fatal(err)
		}
		s.Add(r)
	}
	b, err := s.Encode()
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"192.0.2.10", "51234", "2001:db8::77", "198.51.100.23", "s3cr3t", "token=", "alice",
		"Bearer", "sid=zzz", "private-build", "fragment-xyz", "10.0.0.5"} {
		if strings.Contains(string(b), secret) {
			t.Errorf("stored summary holds %q: %s", secret, b)
		}
	}
	if s.Paths.Items["/login"] != 1 || s.Paths.Items["/api"] != 1 {
		t.Errorf("paths = %v, want the paths without query or fragment", s.Paths.Items)
	}
}

// TestEncodeDecodeRoundTrip: the stored form reads back to the same
// summary, and a payload that does not add up is refused.
func TestEncodeDecodeRoundTrip(t *testing.T) {
	s := NewSummary()
	for i := range 300 {
		s.Add(rec(fmt.Sprintf("svc-%d", i%7), "r", fmt.Sprintf("/p/%d", i), int64(200+i%4*100), int64(i)))
	}
	s.Unreadable = 3
	b, err := s.Encode()
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	if err := equalExact(s, got); err != nil {
		t.Fatal(err)
	}
	b2, _ := got.Encode()
	if string(b) != string(b2) {
		t.Fatal("encoding is not stable")
	}
	bad := strings.Replace(string(b), `"r":300`, `"r":301`, 1)
	if _, err := Decode([]byte(bad)); err == nil {
		t.Fatal("a summary that does not add up was accepted")
	}
}

// metric-calculator.ts parity. v3 counted a log with Duration 0 as having
// no duration; v4 records carry null for that, and 0 ms is a real, fast
// answer.
func TestMetricCalculatorParity(t *testing.T) {
	t.Run("ignores missing durations", func(t *testing.T) {
		s := NewSummary()
		for _, d := range []any{nil, 100, 300} {
			r, _ := ParseRecord(recordJSON(map[string]any{"durationMs": d}))
			s.Add(r)
		}
		mean, _ := s.Latency.Mean()
		p95, _ := s.Latency.Quantile(0.95)
		if s.Latency.Count != 2 || mean != 200 || p95 <= 0 {
			t.Fatalf("samples %d mean %v p95 %v, want 2, 200, > 0", s.Latency.Count, mean, p95)
		}
	})
	t.Run("no latency when no record has one", func(t *testing.T) {
		s := NewSummary()
		for range 2 {
			r, _ := ParseRecord(recordJSON(map[string]any{"durationMs": nil}))
			s.Add(r)
		}
		if _, ok := s.Latency.Quantile(0.95); ok {
			t.Fatal("a p95 without samples")
		}
		if _, ok := s.Latency.Mean(); ok || s.Latency.Count != 0 {
			t.Fatal("a mean without samples")
		}
	})
	t.Run("does not cap backend services at 10", func(t *testing.T) {
		s := NewSummary()
		for i := range 12 {
			r, _ := ParseRecord(recordJSON(map[string]any{"serviceName": fmt.Sprintf("svc-%d", i+1)}))
			s.Add(r)
		}
		if len(s.Services.Items) != 12 {
			t.Fatalf("services = %d, want 12", len(s.Services.Items))
		}
	})
	t.Run("status groups and error rate", func(t *testing.T) {
		s := NewSummary()
		for _, st := range []int64{200, 201, 301, 404, 404, 500, 503} {
			s.Add(rec("a", "r", "/", st, 1))
		}
		if s.Status[Status2xx] != 2 || s.Status[Status3xx] != 1 || s.Errors4xx() != 2 || s.Errors5xx() != 2 {
			t.Fatalf("status groups = %v", s.Status)
		}
	})
	t.Run("top routes sorted by count, cut at the limit", func(t *testing.T) {
		s := NewSummary()
		for i, n := range []int{5, 9, 1, 9, 3} {
			for range n {
				s.Add(rec("a", "r", fmt.Sprintf("/r%d", i), 200, 1))
			}
		}
		got := s.Paths.Sorted()[:3]
		want := []Entry{{"/r1", 9}, {"/r3", 9}, {"/r0", 5}}
		if !slices.Equal(got, want) {
			t.Fatalf("top routes = %v, want %v", got, want)
		}
	})
	t.Run("p95 and p99 by nearest rank", func(t *testing.T) {
		s := NewSummary()
		for i := 1; i <= 100; i++ {
			s.Add(rec("a", "r", "/", 200, int64(i*10)))
		}
		p95, _ := s.Latency.Quantile(0.95) // v3: sorted[ceil(0.95*100)-1] = 950
		p99, _ := s.Latency.Quantile(0.99)
		if math.Abs(p95-950)/950 > RelativeError || math.Abs(p99-990)/990 > RelativeError {
			t.Fatalf("p95 %v p99 %v, want 950 and 990 within 1%%", p95, p99)
		}
	})
}

func TestTopKMergeKeepsLargest(t *testing.T) {
	var a, b TopK
	for i := range DimensionCap {
		a.Add(fmt.Sprintf("k%04d", i), 1)
	}
	b.Add("heavy", 50)
	a.Merge(&b)
	if a.Items["heavy"] != 50 || len(a.Items) != DimensionCap || a.Other != 1 || a.Total() != DimensionCap+50 {
		t.Fatalf("merge kept %d entries, heavy %d, other %d", len(a.Items), a.Items["heavy"], a.Other)
	}
}

func TestFloor(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"2026-01-02T03:04:05.678Z", "2026-01-02T03:04:00Z"},
		{"1969-12-31T23:59:30Z", "1969-12-31T23:59:00Z"},
	} {
		in, _ := parse(c.in)
		if got := Floor(in, 60e9).Format("2006-01-02T15:04:05Z"); got != c.want {
			t.Errorf("Floor(%s) = %s, want %s", c.in, got, c.want)
		}
	}
}
