// Package analytics keeps per-agent summaries of access records: counts,
// status groups, bytes, latency distributions and bounded top lists per
// minute, hour and day. Every part of a summary merges exactly: two
// summaries of disjoint records merge to the summary of all of them, so
// totals and graphs never depend on how many records a browser loaded,
// and minute rows add up to the hour and day rows built from them.
//
// Percentiles come from merged latency histograms, never from averaging
// percentiles. Top lists keep at most DimensionCap entries per bucket; the
// rest is counted in an overflow, so entries plus overflow always equal
// the request total and a list that overflowed is marked approximate.
package analytics

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
)

// RelativeError is the histogram's bound on the relative error of a
// percentile: the value it reports for a rank is within this fraction of
// the true value at that rank.
const RelativeError = 0.01

var (
	gamma    = (1 + RelativeError) / (1 - RelativeError)
	logGamma = math.Log(gamma)
)

// Histogram is a latency distribution in whole milliseconds with
// logarithmic bins of relative width 2*RelativeError. Bin i holds values in
// (gamma^(i-1), gamma^i]; 0 ms has a bin of its own. Merging adds bin by
// bin, so it is exact, associative and commutative.
type Histogram struct {
	Count int64
	Sum   int64 // milliseconds, for the mean
	Min   int64 // valid when Count > 0
	Max   int64
	Zero  int64 // values of 0 ms
	Bins  map[int32]int64
}

func binOf(ms int64) int32 {
	return int32(math.Ceil(math.Log(float64(ms)) / logGamma))
}

// binValue is the value reported for bin i: the point whose relative
// distance to both ends of the bin is RelativeError.
func binValue(i int32) float64 {
	return 2 * math.Pow(gamma, float64(i)) / (gamma + 1)
}

// Add counts one value. Negative values are not latencies and are ignored.
func (h *Histogram) Add(ms int64) {
	if ms < 0 {
		return
	}
	if h.Count == 0 || ms < h.Min {
		h.Min = ms
	}
	if h.Count == 0 || ms > h.Max {
		h.Max = ms
	}
	h.Count++
	h.Sum += ms
	if ms == 0 {
		h.Zero++
		return
	}
	if h.Bins == nil {
		h.Bins = map[int32]int64{}
	}
	h.Bins[binOf(ms)]++
}

// Merge adds o into h.
func (h *Histogram) Merge(o *Histogram) {
	if o.Count == 0 {
		return
	}
	if h.Count == 0 || o.Min < h.Min {
		h.Min = o.Min
	}
	if h.Count == 0 || o.Max > h.Max {
		h.Max = o.Max
	}
	h.Count += o.Count
	h.Sum += o.Sum
	h.Zero += o.Zero
	if len(o.Bins) > 0 && h.Bins == nil {
		h.Bins = make(map[int32]int64, len(o.Bins))
	}
	for i, n := range o.Bins {
		h.Bins[i] += n
	}
}

// Quantile returns the value at rank ceil(q*Count) of the sorted values
// (the nearest-rank method v3 used), within RelativeError of the true
// value, and false when the histogram is empty.
func (h *Histogram) Quantile(q float64) (float64, bool) {
	if h.Count == 0 {
		return 0, false
	}
	rank := max(int64(math.Ceil(q*float64(h.Count))), 1)
	if rank <= h.Zero {
		return 0, true
	}
	seen := h.Zero
	for _, i := range slices.Sorted(maps.Keys(h.Bins)) {
		seen += h.Bins[i]
		if seen >= rank {
			// The exact minimum and maximum tighten the ends.
			return math.Min(math.Max(binValue(i), float64(h.Min)), float64(h.Max)), true
		}
	}
	return float64(h.Max), true
}

// Mean returns the exact mean and false when the histogram is empty.
func (h *Histogram) Mean() (float64, bool) {
	if h.Count == 0 {
		return 0, false
	}
	return float64(h.Sum) / float64(h.Count), true
}

func (h *Histogram) clone() Histogram {
	c := *h
	c.Bins = maps.Clone(h.Bins)
	return c
}

func (h *Histogram) equal(o *Histogram) bool {
	return h.Count == o.Count && h.Sum == o.Sum && h.Zero == o.Zero &&
		(h.Count == 0 || h.Min == o.Min && h.Max == o.Max) &&
		maps.EqualFunc(nonZero(h.Bins), nonZero(o.Bins), func(a, b int64) bool { return a == b })
}

func nonZero(m map[int32]int64) map[int32]int64 {
	out := map[int32]int64{}
	for k, v := range m {
		if v != 0 {
			out[k] = v
		}
	}
	return out
}

// histogramJSON is the stored form: bins as index and count pairs in index
// order, so equal histograms encode to equal bytes.
type histogramJSON struct {
	Count int64      `json:"n,omitempty"`
	Sum   int64      `json:"s,omitempty"`
	Min   int64      `json:"lo,omitempty"`
	Max   int64      `json:"hi,omitempty"`
	Zero  int64      `json:"z,omitempty"`
	Bins  [][2]int64 `json:"b,omitempty"`
}

// MarshalJSON writes the stored form.
func (h Histogram) MarshalJSON() ([]byte, error) {
	out := histogramJSON{Count: h.Count, Sum: h.Sum, Min: h.Min, Max: h.Max, Zero: h.Zero}
	for _, i := range slices.Sorted(maps.Keys(h.Bins)) {
		if n := h.Bins[i]; n != 0 {
			out.Bins = append(out.Bins, [2]int64{int64(i), n})
		}
	}
	return json.Marshal(out)
}

// UnmarshalJSON reads the stored form and checks that its bins add up.
func (h *Histogram) UnmarshalJSON(b []byte) error {
	var in histogramJSON
	if err := json.Unmarshal(b, &in); err != nil {
		return err
	}
	*h = Histogram{Count: in.Count, Sum: in.Sum, Min: in.Min, Max: in.Max, Zero: in.Zero}
	total := in.Zero
	for _, p := range in.Bins {
		if p[0] < math.MinInt32 || p[0] > math.MaxInt32 || p[1] < 0 {
			return fmt.Errorf("histogram bin %d out of range", p[0])
		}
		if h.Bins == nil {
			h.Bins = make(map[int32]int64, len(in.Bins))
		}
		h.Bins[int32(p[0])] += p[1]
		total += p[1]
	}
	if total != in.Count {
		return fmt.Errorf("histogram bins hold %d values, count is %d", total, in.Count)
	}
	return nil
}
