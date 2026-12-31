package analytics

import (
	"fmt"
	"math/rand/v2"
	"testing"
)

// rec returns a record with the fields the tests vary.
func rec(service, router, path string, status, durMs int64) Record {
	return Record{
		HasTime: true, Service: service, Router: router, Host: "example.test", EntryPoint: "websecure",
		Path: path, Status: status, HasStatus: true, DurationMs: durMs, HasDuration: true, Format: "json",
	}
}

// TestBoundedDimensionsOverflowExact: 17 services (#188) and 3,000
// distinct routes in one minute. Per-service totals add up to the request
// total, all 17 services are kept, and the route overflow carries every
// request that has no entry of its own.
func TestBoundedDimensionsOverflowExact(t *testing.T) {
	s := NewSummary()
	total := int64(0)
	for i := range 3000 {
		svc := fmt.Sprintf("svc-%02d@file", i%17)
		s.Add(rec(svc, "router-"+svc, fmt.Sprintf("/route/%d", i), 200, 12))
		total++
	}
	if s.Requests != total {
		t.Fatalf("requests = %d, want %d", s.Requests, total)
	}
	if n := len(s.Services.Items); n != 17 {
		t.Fatalf("active services = %d, want 17", n)
	}
	if got := s.Services.Total(); got != total {
		t.Fatalf("service totals add to %d, want %d", got, total)
	}
	if s.Services.Other != 0 {
		t.Fatalf("service overflow = %d, want 0", s.Services.Other)
	}
	if n := len(s.Paths.Items); n != DimensionCap {
		t.Fatalf("route entries = %d, want the cap %d", n, DimensionCap)
	}
	if got := s.Paths.Total(); got != total {
		t.Fatalf("route entries plus overflow = %d, want %d", got, total)
	}
	if s.Paths.Other != total-DimensionCap || !s.Paths.Approximate() {
		t.Fatalf("route overflow = %d approximate=%v, want %d and true", s.Paths.Other, s.Paths.Approximate(), total-DimensionCap)
	}
}

// TestSummaryMergeAssociative: summaries of random splits of the same
// records merge to the same counts, histograms and dimension totals in
// any grouping and order.
func TestSummaryMergeAssociative(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for round := range 50 {
		var recs []Record
		n := 1 + r.IntN(2000)
		for range n {
			recs = append(recs, rec(fmt.Sprintf("svc-%d", r.IntN(20)), fmt.Sprintf("r-%d", r.IntN(30)),
				fmt.Sprintf("/p/%d", r.IntN(1500)), int64(100+r.IntN(500)), int64(r.ExpFloat64()*80)))
		}
		whole := NewSummary()
		for _, x := range recs {
			whole.Add(x)
		}
		// Split into k random parts, merge left to right and right to left.
		k := 1 + r.IntN(6)
		parts := make([]*Summary, k)
		for i := range parts {
			parts[i] = NewSummary()
		}
		for _, x := range recs {
			parts[r.IntN(k)].Add(x)
		}
		left := NewSummary()
		for _, p := range parts {
			left.Merge(p)
		}
		right := NewSummary()
		for i := k - 1; i >= 0; i-- {
			tmp := parts[i].Clone()
			tmp.Merge(right)
			right = tmp
		}
		for name, got := range map[string]*Summary{"left": left, "right": right} {
			if err := equalExact(whole, got); err != nil {
				t.Fatalf("round %d (%d records, %d parts) %s: %v", round, n, k, name, err)
			}
		}
	}
}
