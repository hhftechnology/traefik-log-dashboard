package oracle

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

// The oracle self-test: a hand-built ledger and a hand-built observed
// stream, with one fault injected at a time. A clean control runs first in
// each test, so a "detected" fault cannot come from an oracle that flags
// everything.

var t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

const (
	testAgents    = 2
	testPerAgent  = 200 // 10 records per second for 20 seconds
	testBucket    = 5 * time.Second
	markerEvery   = 10 // one marker per second per agent
	paintLatency  = 150 * time.Millisecond
	renderDelayed = 6 * time.Second
)

// fixture builds the ledger of a clean run: 2 agents, 10 rps each, one
// invalid line every 50 records, one late event at seq 100.
func fixture() []Record {
	var out []Record
	for a := range testAgents {
		for seq := uint64(1); seq <= testPerAgent; seq++ {
			r := Record{
				Agent:        a,
				Seq:          seq,
				RequestID:    fmt.Sprintf("t-a%03d-%012d", a, seq),
				EventTime:    t0.Add(time.Duration(seq) * 100 * time.Millisecond),
				AppendMonoNS: int64(seq) * int64(100*time.Millisecond),
				Kind:         KindValid,
				Service:      fmt.Sprintf("svc-%02d@file", seq%3),
				Status:       []int{200, 301, 404, 502}[seq%4],
				Bytes:        int64(seq),
				Appended:     true,
			}
			switch {
			case seq%50 == 0:
				r.Kind = KindInvalid
				r.Service, r.Status, r.Bytes = "", 0, 0
			case seq%markerEvery == 0:
				r.Kind = KindMarker
			}
			if seq == 100 {
				r.Late = true
				r.EventTime = r.EventTime.Add(-3 * time.Second)
			}
			out = append(out, r)
		}
	}
	return out
}

// observe builds what a correct system would report for the ledger: per
// agent buckets, totals, the archive of request IDs and a paint for each
// marker after paintLatency.
func observe(ledger []Record) Observed {
	obs := Observed{BucketSeconds: int(testBucket / time.Second)}
	for a := range testAgents {
		ag := ObservedAgent{Agent: a, Services: map[string]int64{}, Statuses: map[string]int64{}}
		counts := map[time.Time]int64{}
		var bytes, invalid int64
		for _, r := range ledger {
			if r.Agent != a || !r.Appended || r.SourceGap {
				continue
			}
			if r.Kind == KindInvalid {
				invalid++
				continue
			}
			counts[r.EventTime.Truncate(testBucket)]++
			ag.Services[r.Service]++
			ag.Statuses[StatusClass(r.Status)]++
			bytes += r.Bytes
			ag.RequestIDs = append(ag.RequestIDs, r.RequestID)
			if r.Kind == KindMarker {
				obs.Paints = append(obs.Paints, Paint{RequestID: r.RequestID, PaintMonoNS: r.AppendMonoNS + int64(paintLatency)})
			}
		}
		keys := make([]time.Time, 0, len(counts))
		for k := range counts {
			keys = append(keys, k)
		}
		slices.SortFunc(keys, func(x, y time.Time) int { return x.Compare(y) })
		for _, k := range keys {
			ag.Buckets = append(ag.Buckets, Bucket{Start: k, Count: counts[k], State: StateComplete})
		}
		ag.Bytes = &bytes
		ag.Invalid = &invalid
		obs.Agents = append(obs.Agents, ag)
	}
	return obs
}

func agentOf(obs *Observed, a int) *ObservedAgent {
	for i := range obs.Agents {
		if obs.Agents[i].Agent == a {
			return &obs.Agents[i]
		}
	}
	panic("no agent")
}

func bucketOf(ag *ObservedAgent, at time.Time) *Bucket {
	for i := range ag.Buckets {
		if ag.Buckets[i].Start.Equal(at.Truncate(testBucket)) {
			return &ag.Buckets[i]
		}
	}
	panic("no bucket")
}

func check(t *testing.T, ledger []Record, obs Observed) Report {
	t.Helper()
	rep, err := Check(ledger, obs, Options{Row: "self-test", Seed: 1})
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	return rep
}

func requireClean(t *testing.T) {
	t.Helper()
	ledger := fixture()
	rep := check(t, ledger, observe(ledger))
	if rep.Missing != 0 || rep.Extra != 0 || rep.Duplicates != 0 || rep.GapsUnreported != 0 ||
		rep.GapsReported != 0 || len(rep.Mismatches) != 0 || rep.Verdict != VerdictPass {
		t.Fatalf("clean control is not clean: %+v", rep)
	}
	if rep.IntervalsChecked == 0 {
		t.Fatal("clean control checked no intervals")
	}
}

func TestOracleDetectsDrop(t *testing.T) {
	requireClean(t)
	ledger := fixture()
	// The ledger says seq 37 of agent 1 was appended; the system never saw it.
	var dropped Record
	for _, r := range ledger {
		if r.Agent == 1 && r.Seq == 37 {
			dropped = r
		}
	}
	shown := ledger[:0:0]
	for _, r := range ledger {
		if r.RequestID != dropped.RequestID {
			shown = append(shown, r)
		}
	}
	obs := observe(shown)
	rep := check(t, ledger, obs)
	if rep.Missing != 1 || !slices.Equal(rep.MissingIDs, []string{dropped.RequestID}) {
		t.Fatalf("missing = %d %v, want 1 [%s]", rep.Missing, rep.MissingIDs, dropped.RequestID)
	}
	if rep.Extra != 0 || rep.Duplicates != 0 || rep.GapsUnreported != 0 || rep.Verdict != VerdictFail {
		t.Fatalf("a drop must change nothing else and fail the run: %+v", rep)
	}

	// Without a request ID archive the drop still shows as a one-record
	// deficit in exactly one bucket.
	for i := range obs.Agents {
		obs.Agents[i].RequestIDs = nil
	}
	rep = check(t, ledger, obs)
	if rep.Missing != 1 || len(rep.DeficitBuckets) != 1 || rep.Verdict != VerdictFail {
		t.Fatalf("without archive: missing = %d buckets %v verdict %s", rep.Missing, rep.DeficitBuckets, rep.Verdict)
	}
}

func TestOracleDetectsDuplicate(t *testing.T) {
	requireClean(t)
	ledger := fixture()
	obs := observe(ledger)
	dup := ledger[42] // agent 0, seq 43, a valid record
	ag := agentOf(&obs, dup.Agent)
	ag.RequestIDs = append(ag.RequestIDs, dup.RequestID)
	bucketOf(ag, dup.EventTime).Count++
	*ag.Bytes += dup.Bytes
	ag.Services[dup.Service]++
	ag.Statuses[StatusClass(dup.Status)]++

	rep := check(t, ledger, obs)
	if rep.Duplicates != 1 || !slices.Equal(rep.DuplicateIDs, []string{dup.RequestID}) {
		t.Fatalf("duplicates = %d %v, want 1 [%s]", rep.Duplicates, rep.DuplicateIDs, dup.RequestID)
	}
	if rep.Missing != 0 || rep.Extra != 0 || rep.Verdict != VerdictFail {
		t.Fatalf("a duplicate must fail the run and nothing else: %+v", rep)
	}

	for i := range obs.Agents {
		obs.Agents[i].RequestIDs = nil
	}
	rep = check(t, ledger, obs)
	if rep.Duplicates != 1 || rep.Verdict != VerdictFail {
		t.Fatalf("without archive: duplicates = %d verdict %s", rep.Duplicates, rep.Verdict)
	}
}

func TestOracleReportsMissingIntervalNotZero(t *testing.T) {
	requireClean(t)
	ledger := fixture()
	at := t0.Add(10 * time.Second) // the third 5 s bucket, which has traffic

	// The system loses a whole bucket and shows it as zero traffic.
	obs := observe(ledger)
	b := bucketOf(agentOf(&obs, 0), at)
	lost := b.Count
	b.Count = 0
	rep := check(t, ledger, obs)
	if rep.GapsUnreported != 1 || rep.Verdict != VerdictFail {
		t.Fatalf("a zero-filled bucket must be flagged: unreported = %d verdict %s", rep.GapsUnreported, rep.Verdict)
	}
	if rep.Missing != lost {
		t.Fatalf("missing = %d, want %d", rep.Missing, lost)
	}

	// The same loss, reported honestly as a gap: no unreported gap, but the
	// records are still missing.
	obs = observe(ledger)
	b = bucketOf(agentOf(&obs, 0), at)
	b.Count, b.State = 0, StateGap
	rep = check(t, ledger, obs)
	if rep.GapsReported != 1 || rep.GapsUnreported != 0 {
		t.Fatalf("reported gap: reported = %d unreported = %d", rep.GapsReported, rep.GapsUnreported)
	}

	// A source gap: the writer was stopped for two buckets, so the ledger
	// expects nothing there and the system must show zero, not a gap.
	ledger = fixture()
	for i := range ledger {
		r := &ledger[i]
		if r.Agent == 1 && !r.EventTime.Before(at) && r.EventTime.Before(at.Add(2*testBucket)) {
			r.Appended, r.SourceGap = false, true
		}
	}
	obs = observe(ledger)
	ag := agentOf(&obs, 1)
	for _, s := range []time.Time{at, at.Add(testBucket)} {
		ag.Buckets = append(ag.Buckets, Bucket{Start: s, Count: 0, State: StateComplete})
	}
	rep = check(t, ledger, obs)
	if rep.GapsUnreported != 0 || rep.FalseGaps != 0 || rep.SourceGapRecords == 0 || rep.Verdict != VerdictPass {
		t.Fatalf("a source gap shown as zero is correct: %+v", rep)
	}
}

func TestOracleDetectsDelayedRender(t *testing.T) {
	requireClean(t)
	ledger := fixture()

	// One marker painted 6 s late is named, though the percentiles hold.
	obs := observe(ledger)
	slow := obs.Paints[5]
	obs.Paints[5].PaintMonoNS += int64(renderDelayed)
	rep := check(t, ledger, obs)
	if rep.Latency == nil || !slices.Contains(rep.Latency.SlowMarkers, slow.RequestID) {
		t.Fatalf("the delayed marker %s is not named: %+v", slow.RequestID, rep.Latency)
	}

	// Every render delayed by 6 s: p99 over 5 s fails the run.
	obs = observe(ledger)
	for i := range obs.Paints {
		obs.Paints[i].PaintMonoNS += int64(renderDelayed)
	}
	rep = check(t, ledger, obs)
	if rep.Latency == nil || rep.Latency.P99MS <= 5000 || rep.Verdict != VerdictFail {
		t.Fatalf("delayed render not detected: %+v", rep.Latency)
	}
	if rep.Missing != 0 || rep.Duplicates != 0 {
		t.Fatalf("a delayed render must not show as loss: %+v", rep)
	}

	// A marker that never paints is counted.
	obs = observe(ledger)
	obs.Paints = obs.Paints[1:]
	rep = check(t, ledger, obs)
	if rep.Latency == nil || rep.Latency.Unpainted != 1 || rep.Verdict != VerdictFail {
		t.Fatalf("an unpainted marker must fail the run: %+v", rep.Latency)
	}
}

func TestOracleInvalidLinesNeverCounted(t *testing.T) {
	ledger := fixture()
	obs := observe(ledger)
	// The system counts one invalid line as a request: an extra record.
	inv := ledger[49] // agent 0 seq 50, invalid
	ag := agentOf(&obs, 0)
	ag.RequestIDs = append(ag.RequestIDs, inv.RequestID)
	bucketOf(ag, inv.EventTime).Count++
	rep := check(t, ledger, obs)
	if rep.Extra != 1 || !slices.Equal(rep.ExtraIDs, []string{inv.RequestID}) || rep.Verdict != VerdictFail {
		t.Fatalf("an invalid line counted as valid must be extra: %+v", rep)
	}

	// A wrong invalid counter is a mismatch.
	obs = observe(ledger)
	*agentOf(&obs, 1).Invalid = 0
	rep = check(t, ledger, obs)
	if len(rep.Mismatches) != 1 || rep.Verdict != VerdictFail {
		t.Fatalf("invalid counter mismatch not reported: %v", rep.Mismatches)
	}
}

func TestOracleLateEventCountsInItsOwnInterval(t *testing.T) {
	ledger := fixture()
	obs := observe(ledger)
	// Count the late record (agent 0 seq 100) in its append interval
	// instead of its event interval: one bucket short, one over.
	late := ledger[99]
	ag := agentOf(&obs, 0)
	bucketOf(ag, late.EventTime).Count--
	bucketOf(ag, t0.Add(time.Duration(late.Seq)*100*time.Millisecond)).Count++
	rep := check(t, ledger, obs)
	if rep.Missing != 1 || rep.Duplicates != 1 || rep.Verdict != VerdictFail {
		t.Fatalf("late event in the wrong interval: %+v", rep)
	}
}
