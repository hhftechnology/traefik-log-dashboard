// Package oracle generates numbered access records for the
// window-beyond-tail tests and works out, from the generated sequence
// alone, what any correct reader must report for a window of them. It
// shares no code with the analytics package: the expected values are
// computed here by plain counting and sorting, so a fault in the
// summaries cannot hide in the oracle as well. Only tests import it.
package oracle

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"math/rand/v2"
	"slices"
	"sort"
	"strconv"
	"time"
)

// Event is one generated access record.
type Event struct {
	N             int // 1-based position in the generated sequence
	Time          time.Time
	Service       string
	Router        string
	Path          string
	Status        int
	DurationMs    int64
	RequestBytes  int64
	ResponseBytes int64
}

// Spec describes a generated sequence: Warmup records at one per second
// before Start, Events records spread evenly over Span from Start, with
// 4xx and 5xx statuses only during the first ErrorSpan, then Tail records
// at one per second from Start+Span.
type Spec struct {
	Start     time.Time
	Span      time.Duration
	Events    int
	Services  int
	ErrorSpan time.Duration
	Warmup    int
	Tail      int
	Seed      uint64
}

// WindowSpec is the packet's case: 30,000 records over five minutes (100
// per second) across 17 services (#188), errors only in minute one.
func WindowSpec(start time.Time) Spec {
	return Spec{Start: start, Span: 5 * time.Minute, Events: 30_000, Services: 17,
		ErrorSpan: time.Minute, Warmup: 20, Tail: 50, Seed: 223}
}

// Window is the interval the window events fill: [Start, Start+Span).
func (s Spec) Window() (from, to time.Time) { return s.Start, s.Start.Add(s.Span) }

// Generate returns the whole sequence in time order: warm-up, window and
// tail records, numbered from 1. The same Spec always gives the same
// sequence.
func Generate(s Spec) []Event {
	r := rand.New(rand.NewPCG(s.Seed, 188))
	var out []Event
	add := func(at time.Time, svc int, inErrors bool) {
		n := len(out) + 1
		name := fmt.Sprintf("svc-%02d@docker", svc)
		e := Event{N: n, Time: at.UTC(), Service: name, Router: "r-" + name,
			Path: "/api/item/" + strconv.Itoa(n*7%97), Status: 200,
			RequestBytes: int64(100 + n%400), ResponseBytes: int64(500 + n*31%20_000)}
		switch {
		case inErrors && n%10 == 3:
			e.Status = 500
		case inErrors && n%10 == 7:
			e.Status = 404
		case inErrors && n%25 == 0:
			e.Status = 503
		case n%9 == 0:
			e.Status = 304
		case n%13 == 0:
			e.Status = 201
		}
		// A long-tailed latency with some zeros and rare slow requests.
		e.DurationMs = int64(r.ExpFloat64() * 40)
		if n%997 == 0 {
			e.DurationMs = 2_000 + int64(r.IntN(3_000))
		}
		out = append(out, e)
	}
	for i := range s.Warmup {
		add(s.Start.Add(time.Duration(i-s.Warmup)*time.Second), i%s.Services, false)
	}
	step := s.Span / time.Duration(s.Events)
	for i := range s.Events {
		at := s.Start.Add(time.Duration(i) * step)
		add(at, i%s.Services, at.Sub(s.Start) < s.ErrorSpan)
	}
	for i := range s.Tail {
		add(s.Start.Add(s.Span+time.Duration(i)*time.Second), i%s.Services, false)
	}
	return out
}

// Line is the event as one line of the agent's access record
// (api/events/log.schema.json), ending in a newline.
func (e Event) Line() []byte {
	rec := map[string]any{
		"format": "json", "timestamp": e.Time.Format("2006-01-02T15:04:05.000Z"),
		"requestMethod": "GET", "requestScheme": "https", "requestProtocol": "HTTP/2.0",
		"requestHost": "oracle.test", "requestPath": e.Path,
		"downstreamStatus": e.Status, "originStatus": e.Status,
		"durationMs": e.DurationMs, "originDurationMs": e.DurationMs,
		"requestContentBytes": e.RequestBytes, "downstreamContentBytes": e.ResponseBytes,
		"entryPointName": "websecure", "routerName": e.Router, "serviceName": e.Service,
		"headers": map[string]any{"request": map[string]string{"User-Agent": "oracle/1.0"}},
	}
	b, _ := json.Marshal(rec)
	return append(b, '\n')
}

// Totals are what a reader reports for one window. Every field is exact
// except P95 and P99, which a summary may report within a relative error.
type Totals struct {
	Requests      int64
	Errors4xx     int64
	Errors5xx     int64
	Statuses      map[int]int64    // by exact status code
	Services      map[string]int64 // requests per service
	RequestBytes  int64
	ResponseBytes int64
	P95, P99      float64 // nearest rank; 0 when there are no requests
	// Minutes holds the requests of each minute that has data, by the
	// minute's start; a minute with no entry was reported missing.
	Minutes map[time.Time]int64
}

// ErrorRate is the share of requests that got a 4xx or 5xx status.
func (t Totals) ErrorRate() float64 {
	if t.Requests == 0 {
		return 0
	}
	return float64(t.Errors4xx+t.Errors5xx) / float64(t.Requests)
}

// Expected computes the totals of the events in [from, to). Every minute
// of the window gets an entry, even one with no events: the oracle's
// reader was running the whole time.
func Expected(events []Event, from, to time.Time) Totals {
	t := Totals{Statuses: map[int]int64{}, Services: map[string]int64{}, Minutes: map[time.Time]int64{}}
	for m := from.Truncate(time.Minute); m.Before(to); m = m.Add(time.Minute) {
		t.Minutes[m] = 0
	}
	var durations []int64
	for _, e := range events {
		if e.Time.Before(from) || !e.Time.Before(to) {
			continue
		}
		t.Requests++
		switch {
		case e.Status >= 400 && e.Status < 500:
			t.Errors4xx++
		case e.Status >= 500 && e.Status < 600:
			t.Errors5xx++
		}
		t.Statuses[e.Status]++
		t.Services[e.Service]++
		t.RequestBytes += e.RequestBytes
		t.ResponseBytes += e.ResponseBytes
		t.Minutes[e.Time.Truncate(time.Minute)]++
		durations = append(durations, e.DurationMs)
	}
	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
	t.P95, t.P99 = nearestRank(durations, 0.95), nearestRank(durations, 0.99)
	return t
}

// nearestRank is the value at rank ceil(q*n) of sorted values.
func nearestRank(sorted []int64, q float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	rank := max(int(math.Ceil(q*float64(len(sorted)))), 1)
	return float64(sorted[rank-1])
}

// Diff lists every way got differs from want, empty when they agree.
// Counts, bytes, statuses, services and minutes must match exactly; P95
// and P99 may differ by relErr of the expected value.
func Diff(want, got Totals, relErr float64) []string {
	var out []string
	num := func(name string, w, g int64) {
		if w != g {
			out = append(out, fmt.Sprintf("%s: got %d, want %d", name, g, w))
		}
	}
	num("requests", want.Requests, got.Requests)
	num("4xx errors", want.Errors4xx, got.Errors4xx)
	num("5xx errors", want.Errors5xx, got.Errors5xx)
	if w, g := want.ErrorRate(), got.ErrorRate(); w != g {
		out = append(out, fmt.Sprintf("error rate: got %.6f, want %.6f", g, w))
	}
	num("request bytes", want.RequestBytes, got.RequestBytes)
	num("response bytes", want.ResponseBytes, got.ResponseBytes)
	num("active services", int64(len(want.Services)), int64(len(got.Services)))
	for _, k := range union(want.Services, got.Services) {
		num("service "+k, want.Services[k], got.Services[k])
	}
	for _, k := range union(want.Statuses, got.Statuses) {
		num("status "+strconv.Itoa(k), want.Statuses[k], got.Statuses[k])
	}
	for _, m := range slices.SortedFunc(maps.Keys(want.Minutes), time.Time.Compare) {
		g, ok := got.Minutes[m]
		if !ok {
			out = append(out, fmt.Sprintf("minute %s: missing, want %d requests", m.Format("15:04"), want.Minutes[m]))
			continue
		}
		num("minute "+m.Format("15:04"), want.Minutes[m], g)
	}
	for _, m := range slices.SortedFunc(maps.Keys(got.Minutes), time.Time.Compare) {
		if _, ok := want.Minutes[m]; !ok {
			out = append(out, fmt.Sprintf("minute %s: %d requests outside the window", m.Format("15:04"), got.Minutes[m]))
		}
	}
	quant := func(name string, w, g float64) {
		if math.Abs(g-w) > relErr*w+1e-9 {
			out = append(out, fmt.Sprintf("%s: got %.2f ms, want %.0f ms within %.0f%%", name, g, w, relErr*100))
		}
	}
	quant("p95", want.P95, got.P95)
	quant("p99", want.P99, got.P99)
	return out
}

func union[K int | string](a, b map[K]int64) []K {
	keys := map[K]bool{}
	for k := range a {
		keys[k] = true
	}
	for k := range b {
		keys[k] = true
	}
	return slices.Sorted(maps.Keys(keys))
}

// Without returns the events whose N is not in drop.
func Without(events []Event, drop map[int]bool) []Event {
	out := make([]Event, 0, len(events))
	for _, e := range events {
		if !drop[e.N] {
			out = append(out, e)
		}
	}
	return out
}
