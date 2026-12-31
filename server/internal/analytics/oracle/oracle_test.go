package oracle

import (
	"slices"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)

// TestOracleExpectedByHand: totals of a small sequence worked out by hand.
func TestOracleExpectedByHand(t *testing.T) {
	var events []Event
	for i := 1; i <= 100; i++ {
		e := Event{N: i, Time: t0.Add(time.Duration(i) * time.Second), Service: "a", Status: 200,
			DurationMs: int64(i), RequestBytes: 1, ResponseBytes: 2}
		if i%10 == 0 {
			e.Status, e.Service = 500, "b"
		}
		if i == 7 {
			e.Status = 404
		}
		events = append(events, e)
	}
	events = append(events, Event{N: 101, Time: t0.Add(5 * time.Minute), Status: 500}) // outside
	got := Expected(events, t0, t0.Add(5*time.Minute))
	switch {
	case got.Requests != 100, got.Errors5xx != 10, got.Errors4xx != 1:
		t.Fatalf("counts %+v", got)
	case got.Services["a"] != 90 || got.Services["b"] != 10 || len(got.Services) != 2:
		t.Fatalf("services %v", got.Services)
	case got.RequestBytes != 100 || got.ResponseBytes != 200:
		t.Fatalf("bytes %d %d", got.RequestBytes, got.ResponseBytes)
	case got.P95 != 95 || got.P99 != 99:
		t.Fatalf("p95 %v p99 %v, want 95 and 99", got.P95, got.P99)
	case got.ErrorRate() != 0.11:
		t.Fatalf("error rate %v", got.ErrorRate())
	}
	// 59 records in 10:00 (seconds 1 to 59), 41 in 10:01, none after.
	want := map[time.Time]int64{t0: 59, t0.Add(time.Minute): 41, t0.Add(2 * time.Minute): 0,
		t0.Add(3 * time.Minute): 0, t0.Add(4 * time.Minute): 0}
	for m, n := range want {
		if v, ok := got.Minutes[m]; !ok || v != n {
			t.Fatalf("minute %s = %d (%v), want %d", m.Format("15:04"), v, ok, n)
		}
	}
	if len(got.Minutes) != 5 {
		t.Fatalf("%d minutes, want 5", len(got.Minutes))
	}
}

// TestOracleGenerateShape: the packet's sequence is 30,000 records in the
// window at 100 per second over 17 services, with 4xx and 5xx only in
// minute one, and the same every time.
func TestOracleGenerateShape(t *testing.T) {
	spec := WindowSpec(t0)
	events := Generate(spec)
	from, to := spec.Window()
	got := Expected(events, from, to)
	if got.Requests != 30_000 || len(got.Services) != 17 {
		t.Fatalf("requests %d services %d", got.Requests, len(got.Services))
	}
	for m, n := range got.Minutes {
		if n != 6_000 {
			t.Fatalf("minute %s has %d records, want 6,000", m.Format("15:04"), n)
		}
	}
	later := Expected(events, from.Add(time.Minute), to)
	if later.Errors4xx != 0 || later.Errors5xx != 0 {
		t.Fatalf("errors after minute one: %d 4xx, %d 5xx", later.Errors4xx, later.Errors5xx)
	}
	if got.Errors4xx == 0 || got.Errors5xx == 0 {
		t.Fatal("no errors in minute one")
	}
	if len(events) != spec.Warmup+spec.Events+spec.Tail {
		t.Fatalf("%d events", len(events))
	}
	if !slices.Equal(events, Generate(spec)) {
		t.Fatal("the sequence is not deterministic")
	}
	for i, e := range events {
		if e.N != i+1 || i > 0 && e.Time.Before(events[i-1].Time) {
			t.Fatalf("event %d out of order", i)
		}
	}
}

// TestOracleDiff: equal totals have no differences; each kind of change
// is reported, and percentiles get their relative tolerance only.
func TestOracleDiff(t *testing.T) {
	spec := WindowSpec(t0)
	events := Generate(spec)
	from, to := spec.Window()
	want := Expected(events, from, to)
	if d := Diff(want, Expected(events, from, to), 0.01); len(d) != 0 {
		t.Fatalf("equal totals differ: %v", d)
	}
	got := Expected(events, from, to)
	got.P95 = want.P95 * 1.009
	if d := Diff(want, got, 0.01); len(d) != 0 {
		t.Fatalf("p95 within 1%% reported: %v", d)
	}
	got.P99 = want.P99 * 1.02
	got.Services["svc-00@docker"]--
	got.Statuses[200]++
	delete(got.Minutes, t0.Add(2*time.Minute))
	got.Minutes[t0.Add(9*time.Minute)] = 1
	d := strings.Join(Diff(want, got, 0.01), "\n")
	for _, s := range []string{"p99:", "service svc-00@docker:", "status 200:", "minute 10:02: missing", "minute 10:09: 1 requests outside"} {
		if !strings.Contains(d, s) {
			t.Errorf("%q not reported in:\n%s", s, d)
		}
	}
}
