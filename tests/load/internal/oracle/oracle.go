// Package oracle reconciles what a load run wrote with what the system under
// test reported. It reads only the generator's ledger and the system's
// observed results, both as plain data; it imports nothing from the agent,
// the server or the generator, so a bug shared with either cannot hide.
//
// Checks: every valid record counted once per agent and interval (missing,
// extra and duplicate request IDs when the system's request archive is
// available, bucket deficits and surpluses always), an interval with
// expected traffic never shown as zero (it must be reported as a gap), an
// interval with no source traffic shown as zero, invalid lines never in
// valid totals, per agent service, status class and byte totals, and
// source-to-paint latency of marker records.
package oracle

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"sort"
	"strconv"
	"time"
)

// Ledger record kinds. Markers are valid records the latency probe watches
// for; they count in every total like any other valid record.
const (
	KindValid   = "valid"
	KindInvalid = "invalid"
	KindMarker  = "marker"
)

// Bucket states as the system reports them.
const (
	StateComplete   = "complete"
	StateGap        = "gap"
	StateIncomplete = "incomplete"
)

// Verdicts.
const (
	VerdictPass = "pass"
	VerdictFail = "fail"
)

// Record is one ledger line, as the generator writes it.
type Record struct {
	Agent        int       `json:"agent"`
	Seq          uint64    `json:"seq"`
	RequestID    string    `json:"request_id"`
	EventTime    time.Time `json:"event_time"`
	AppendMonoNS int64     `json:"append_mono_ns"`
	Kind         string    `json:"kind"`
	Service      string    `json:"service,omitempty"`
	Status       int       `json:"status,omitempty"`
	Bytes        int64     `json:"bytes,omitempty"`
	Late         bool      `json:"late,omitempty"`
	// Appended is true when the ledger says the line reached the file. A
	// dropped-record fault keeps it true and skips the write, so the
	// oracle must find the loss.
	Appended bool `json:"appended"`
	// SourceGap is true when the writer was stopped on purpose: the
	// record was never written and nothing is expected for it.
	SourceGap bool `json:"source_gap,omitempty"`
}

// Bucket is one interval of one agent as the system reports it.
type Bucket struct {
	Start time.Time `json:"start"`
	Count int64     `json:"count"`
	State string    `json:"state"`
}

// ObservedAgent is what the system reports for one agent. A nil map or
// pointer means the system did not report that total; it is then not
// checked.
type ObservedAgent struct {
	Agent      int              `json:"agent"`
	Buckets    []Bucket         `json:"buckets"`
	Services   map[string]int64 `json:"services,omitempty"`
	Statuses   map[string]int64 `json:"statuses,omitempty"`
	Bytes      *int64           `json:"bytes,omitempty"`
	Invalid    *int64           `json:"invalid,omitempty"`
	RequestIDs []string         `json:"request_ids,omitempty"`
}

// Paint is the moment the harness saw a marker painted, on the same
// monotonic clock as the ledger's append_mono_ns.
type Paint struct {
	RequestID   string `json:"request_id"`
	PaintMonoNS int64  `json:"paint_mono_ns"`
}

// Observed is the system's side of a run.
type Observed struct {
	BucketSeconds int             `json:"bucket_seconds"`
	Agents        []ObservedAgent `json:"agents"`
	// Paints is nil when latency was not measured in this run.
	Paints []Paint `json:"paints,omitempty"`
}

// Options set the run's identity and limits. Zero limits take the release
// gate values: 95 percent within 2 s and 99 percent within 5 s.
type Options struct {
	Row            string
	Seed           uint64
	P95Limit       time.Duration
	P99Limit       time.Duration
	RequireLatency bool
}

// Latency summarises source-to-paint times of markers.
type Latency struct {
	Samples      int      `json:"samples"`
	P50MS        float64  `json:"p50_ms"`
	P95MS        float64  `json:"p95_ms"`
	P99MS        float64  `json:"p99_ms"`
	MaxMS        float64  `json:"max_ms"`
	SlowestAgent int      `json:"slowest_agent"`
	SlowestP99MS float64  `json:"slowest_agent_p99_ms"`
	Unpainted    int      `json:"unpainted"`
	SlowMarkers  []string `json:"slow_markers,omitempty"`
}

// Report is the oracle's result.
type Report struct {
	Row              string   `json:"row"`
	Seed             uint64   `json:"seed"`
	IntervalsChecked int      `json:"intervals_checked"`
	Expected         int64    `json:"expected_valid"`
	ExpectedInvalid  int64    `json:"expected_invalid"`
	SourceGapRecords int64    `json:"source_gap_records"`
	LateRecords      int64    `json:"late_records"`
	Missing          int64    `json:"missing"`
	MissingIDs       []string `json:"missing_ids,omitempty"`
	Extra            int64    `json:"extra"`
	ExtraIDs         []string `json:"extra_ids,omitempty"`
	Duplicates       int64    `json:"duplicates"`
	DuplicateIDs     []string `json:"duplicate_ids,omitempty"`
	DeficitBuckets   []string `json:"deficit_buckets,omitempty"`
	SurplusBuckets   []string `json:"surplus_buckets,omitempty"`
	GapsReported     int      `json:"gaps_reported"`
	GapsUnreported   int      `json:"gaps_unreported"`
	FalseGaps        int      `json:"false_gaps"`
	Mismatches       []string `json:"mismatches,omitempty"`
	Latency          *Latency `json:"latency,omitempty"`
	Verdict          string   `json:"verdict"`
	Reasons          []string `json:"reasons,omitempty"`
}

// listCap bounds the request IDs listed per category; the counts stay exact.
const listCap = 1000

// StatusClass maps a status to the class the totals use: "0" for status
// 0, "2xx" and so on.
func StatusClass(status int) string {
	if status <= 0 || status >= 1000 {
		return strconv.Itoa(max(status, 0))
	}
	return strconv.Itoa(status/100) + "xx"
}

type agentExpect struct {
	buckets  map[time.Time]int64
	gapOnly  map[time.Time]bool // buckets whose only records are source gaps
	services map[string]int64
	statuses map[string]int64
	bytes    int64
	invalid  int64
}

// Check reconciles the ledger with the observed results.
func Check(ledger []Record, obs Observed, opt Options) (Report, error) {
	if obs.BucketSeconds <= 0 {
		return Report{}, errors.New("observed bucket_seconds must be positive")
	}
	bucket := time.Duration(obs.BucketSeconds) * time.Second
	p95, p99 := opt.P95Limit, opt.P99Limit
	if p95 == 0 {
		p95 = 2 * time.Second
	}
	if p99 == 0 {
		p99 = 5 * time.Second
	}
	rep := Report{Row: opt.Row, Seed: opt.Seed}

	exp := map[int]*agentExpect{}
	countable := map[string]Record{} // request ID -> record expected in the archive
	invalidIDs := map[string]bool{}
	markers := map[string]Record{}
	for _, r := range ledger {
		e := exp[r.Agent]
		if e == nil {
			e = &agentExpect{buckets: map[time.Time]int64{}, gapOnly: map[time.Time]bool{},
				services: map[string]int64{}, statuses: map[string]int64{}}
			exp[r.Agent] = e
		}
		at := r.EventTime.UTC().Truncate(bucket)
		if r.SourceGap || !r.Appended {
			rep.SourceGapRecords++
			if _, ok := e.buckets[at]; !ok {
				e.gapOnly[at] = true
			}
			continue
		}
		switch r.Kind {
		case KindInvalid:
			e.invalid++
			rep.ExpectedInvalid++
			invalidIDs[r.RequestID] = true
			continue
		case KindValid, KindMarker:
		default:
			return Report{}, fmt.Errorf("ledger agent %d seq %d: unknown kind %q", r.Agent, r.Seq, r.Kind)
		}
		if _, dup := countable[r.RequestID]; dup {
			return Report{}, fmt.Errorf("ledger repeats request ID %s", r.RequestID)
		}
		countable[r.RequestID] = r
		delete(e.gapOnly, at)
		e.buckets[at]++
		e.services[r.Service]++
		e.statuses[StatusClass(r.Status)]++
		e.bytes += r.Bytes
		rep.Expected++
		if r.Late {
			rep.LateRecords++
		}
		if r.Kind == KindMarker {
			markers[r.RequestID] = r
		}
	}

	seen := map[int]bool{}
	var deficit, surplus int64
	archive := false
	archiveCount := map[string]int{}
	for _, ag := range obs.Agents {
		if seen[ag.Agent] {
			return Report{}, fmt.Errorf("observed agent %d is listed twice", ag.Agent)
		}
		seen[ag.Agent] = true
		e := exp[ag.Agent]
		if e == nil {
			e = &agentExpect{buckets: map[time.Time]int64{}, gapOnly: map[time.Time]bool{}}
		}
		got := map[time.Time]Bucket{}
		for _, b := range ag.Buckets {
			at := b.Start.UTC()
			if !at.Equal(at.Truncate(bucket)) {
				return Report{}, fmt.Errorf("agent %d bucket %s is not aligned to %s", ag.Agent, at.Format(time.RFC3339), bucket)
			}
			if _, dup := got[at]; dup {
				return Report{}, fmt.Errorf("agent %d bucket %s is listed twice", ag.Agent, at.Format(time.RFC3339))
			}
			got[at] = b
		}
		starts := slices.Collect(maps.Keys(e.buckets))
		for at := range e.gapOnly {
			starts = append(starts, at)
		}
		for at := range got {
			if _, ok := e.buckets[at]; !ok && !e.gapOnly[at] {
				starts = append(starts, at)
			}
		}
		slices.SortFunc(starts, func(x, y time.Time) int { return x.Compare(y) })
		for _, at := range starts {
			rep.IntervalsChecked++
			want := e.buckets[at]
			b, ok := got[at]
			label := fmt.Sprintf("a%03d@%s", ag.Agent, at.Format(time.RFC3339))
			if want == 0 {
				// Nothing reached the source: zero and complete.
				if ok && b.Count > 0 {
					surplus += b.Count
					rep.SurplusBuckets = appendCap(rep.SurplusBuckets, fmt.Sprintf("%s +%d", label, b.Count))
				}
				if ok && b.State != StateComplete && b.State != "" {
					rep.FalseGaps++
				}
				continue
			}
			if !ok || ((b.State == StateComplete || b.State == "") && b.Count == 0) {
				// Expected traffic shown as zero, or not shown at all.
				rep.GapsUnreported++
			} else if b.State == StateGap || b.State == StateIncomplete {
				rep.GapsReported++
			}
			switch {
			case b.Count < want:
				deficit += want - b.Count
				rep.DeficitBuckets = appendCap(rep.DeficitBuckets, fmt.Sprintf("%s -%d", label, want-b.Count))
			case b.Count > want:
				surplus += b.Count - want
				rep.SurplusBuckets = appendCap(rep.SurplusBuckets, fmt.Sprintf("%s +%d", label, b.Count-want))
			}
		}
		rep.Mismatches = append(rep.Mismatches, compareTotals(ag, e)...)
		if ag.RequestIDs != nil {
			archive = true
			for _, id := range ag.RequestIDs {
				archiveCount[id]++
			}
		}
	}
	for a := range exp {
		if !seen[a] && (len(exp[a].buckets) > 0 || exp[a].invalid > 0) {
			rep.Mismatches = append(rep.Mismatches, fmt.Sprintf("agent %d: not reported", a))
			for _, n := range exp[a].buckets {
				deficit += n
			}
		}
	}

	// The archive names the records; the buckets catch what an archive
	// cannot (a record stored but counted in the wrong interval or not
	// counted at all). Each count is the larger of the two.
	var extraIDs int64
	if archive {
		for id, n := range archiveCount {
			if _, ok := countable[id]; !ok {
				extraIDs += int64(n)
				rep.ExtraIDs = append(rep.ExtraIDs, id)
				continue
			}
			if n > 1 {
				rep.DuplicateIDs = append(rep.DuplicateIDs, id)
				rep.Duplicates += int64(n - 1)
			}
		}
		for id := range countable {
			if archiveCount[id] == 0 {
				rep.MissingIDs = append(rep.MissingIDs, id)
			}
		}
		rep.Missing = int64(len(rep.MissingIDs))
		rep.Extra = extraIDs
		sortCap(&rep.MissingIDs)
		sortCap(&rep.ExtraIDs)
		sortCap(&rep.DuplicateIDs)
	}
	rep.Missing = max(rep.Missing, deficit)
	rep.Duplicates = max(rep.Duplicates, surplus-extraIDs)

	if obs.Paints != nil {
		rep.Latency = latency(markers, obs.Paints, p99)
	}
	verdict(&rep, opt, p95, p99)
	return rep, nil
}

func compareTotals(ag ObservedAgent, e *agentExpect) []string {
	var out []string
	if ag.Invalid != nil && *ag.Invalid != e.invalid {
		out = append(out, fmt.Sprintf("agent %d: invalid %d, expected %d", ag.Agent, *ag.Invalid, e.invalid))
	}
	if ag.Bytes != nil && *ag.Bytes != e.bytes {
		out = append(out, fmt.Sprintf("agent %d: bytes %d, expected %d", ag.Agent, *ag.Bytes, e.bytes))
	}
	out = append(out, compareMap(ag.Agent, "service", ag.Services, e.services)...)
	out = append(out, compareMap(ag.Agent, "status", ag.Statuses, e.statuses)...)
	return out
}

func compareMap(agent int, what string, got, want map[string]int64) []string {
	if got == nil {
		return nil
	}
	keys := slices.Sorted(maps.Keys(want))
	for k := range got {
		if _, ok := want[k]; !ok {
			keys = append(keys, k)
		}
	}
	var out []string
	for _, k := range keys {
		if got[k] != want[k] {
			out = append(out, fmt.Sprintf("agent %d: %s %s %d, expected %d", agent, what, k, got[k], want[k]))
		}
	}
	return out
}

func latency(markers map[string]Record, paints []Paint, slow time.Duration) *Latency {
	first := map[string]int64{}
	for _, p := range paints {
		if v, ok := first[p.RequestID]; !ok || p.PaintMonoNS < v {
			first[p.RequestID] = p.PaintMonoNS
		}
	}
	lat := &Latency{SlowestAgent: -1}
	var all []float64
	perAgent := map[int][]float64{}
	ids := slices.Sorted(maps.Keys(markers))
	for _, id := range ids {
		r := markers[id]
		paint, ok := first[id]
		if !ok {
			lat.Unpainted++
			continue
		}
		ms := float64(paint-r.AppendMonoNS) / float64(time.Millisecond)
		all = append(all, ms)
		perAgent[r.Agent] = append(perAgent[r.Agent], ms)
		if ms > float64(slow)/float64(time.Millisecond) {
			lat.SlowMarkers = appendCap(lat.SlowMarkers, id)
		}
	}
	lat.Samples = len(all)
	if len(all) == 0 {
		return lat
	}
	sort.Float64s(all)
	lat.P50MS, lat.P95MS, lat.P99MS = rank(all, 0.50), rank(all, 0.95), rank(all, 0.99)
	lat.MaxMS = all[len(all)-1]
	for _, a := range slices.Sorted(maps.Keys(perAgent)) {
		v := perAgent[a]
		sort.Float64s(v)
		if p := rank(v, 0.99); lat.SlowestAgent < 0 || p > lat.SlowestP99MS {
			lat.SlowestAgent, lat.SlowestP99MS = a, p
		}
	}
	return lat
}

// rank is the nearest-rank percentile of sorted values.
func rank(sorted []float64, p float64) float64 {
	i := int(math.Ceil(p*float64(len(sorted)))) - 1
	return sorted[min(max(i, 0), len(sorted)-1)]
}

func verdict(rep *Report, opt Options, p95, p99 time.Duration) {
	fail := func(format string, a ...any) { rep.Reasons = append(rep.Reasons, fmt.Sprintf(format, a...)) }
	if rep.Missing > 0 {
		fail("%d valid records missing", rep.Missing)
	}
	if rep.Extra > 0 {
		fail("%d records the ledger does not expect", rep.Extra)
	}
	if rep.Duplicates > 0 {
		fail("%d records counted more than once", rep.Duplicates)
	}
	if len(rep.DeficitBuckets) > 0 || len(rep.SurplusBuckets) > 0 {
		fail("%d intervals short, %d over", len(rep.DeficitBuckets), len(rep.SurplusBuckets))
	}
	if rep.GapsUnreported > 0 {
		fail("%d intervals with traffic shown as zero or not shown", rep.GapsUnreported)
	}
	if rep.FalseGaps > 0 {
		fail("%d intervals with no source traffic not shown as complete zero", rep.FalseGaps)
	}
	if len(rep.Mismatches) > 0 {
		fail("%d total mismatches", len(rep.Mismatches))
	}
	if l := rep.Latency; l == nil {
		if opt.RequireLatency {
			fail("latency was not measured")
		}
	} else {
		if l.Unpainted > 0 {
			fail("%d markers never painted", l.Unpainted)
		}
		if l.Samples == 0 && l.Unpainted == 0 && opt.RequireLatency {
			fail("no markers to measure")
		}
		if l.Samples > 0 && l.P95MS > ms(p95) {
			fail("p95 %.0f ms over %.0f ms", l.P95MS, ms(p95))
		}
		if l.Samples > 0 && l.P99MS > ms(p99) {
			fail("p99 %.0f ms over %.0f ms", l.P99MS, ms(p99))
		}
	}
	rep.Verdict = VerdictPass
	if len(rep.Reasons) > 0 {
		rep.Verdict = VerdictFail
	}
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

func appendCap(list []string, s string) []string {
	if len(list) >= listCap {
		return list
	}
	return append(list, s)
}

func sortCap(list *[]string) {
	slices.Sort(*list)
	if len(*list) > listCap {
		*list = (*list)[:listCap]
	}
}

// ReadLedger decodes JSON lines of ledger records.
func ReadLedger(dec *json.Decoder) ([]Record, error) {
	var out []Record
	for dec.More() {
		var r Record
		if err := dec.Decode(&r); err != nil {
			return nil, fmt.Errorf("ledger record %d: %w", len(out)+1, err)
		}
		out = append(out, r)
	}
	return out, nil
}
