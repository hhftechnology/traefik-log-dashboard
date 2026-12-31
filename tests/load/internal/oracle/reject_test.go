package oracle

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

// Input the oracle cannot reconcile is an error, never a verdict.
func TestCheckRefusesInconsistentInput(t *testing.T) {
	for _, tc := range []struct {
		name    string
		breakIt func(l []Record, o *Observed) []Record
		want    string
	}{
		{"no bucket size", func(l []Record, o *Observed) []Record { o.BucketSeconds = 0; return l }, "bucket_seconds must be positive"},
		{"unknown kind", func(l []Record, _ *Observed) []Record { l[3].Kind = "other"; return l }, `unknown kind "other"`},
		{"repeated request id", func(l []Record, _ *Observed) []Record { l[3].RequestID = l[2].RequestID; return l }, "repeats request ID"},
		{"agent listed twice", func(l []Record, o *Observed) []Record { o.Agents = append(o.Agents, o.Agents[0]); return l }, "agent 0 is listed twice"},
		{"unaligned bucket", func(l []Record, o *Observed) []Record {
			o.Agents[0].Buckets[0].Start = o.Agents[0].Buckets[0].Start.Add(time.Second)
			return l
		}, "is not aligned"},
		{"bucket listed twice", func(l []Record, o *Observed) []Record {
			o.Agents[0].Buckets = append(o.Agents[0].Buckets, o.Agents[0].Buckets[0])
			return l
		}, "is listed twice"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ledger := fixture()
			obs := observe(ledger)
			ledger = tc.breakIt(ledger, &obs)
			if _, err := Check(ledger, obs, Options{}); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error containing %q", err, tc.want)
			}
		})
	}
}

// An interval nobody wrote to must be shown as a complete zero.
func TestQuietIntervals(t *testing.T) {
	requireClean(t)
	quiet := t0.Add(time.Hour)
	for _, tc := range []struct {
		name    string
		bucket  Bucket
		verdict string
		check   func(Report) bool
	}{
		{"complete zero", Bucket{Start: quiet, State: StateComplete}, VerdictPass, func(r Report) bool { return r.FalseGaps == 0 && r.Extra == 0 }},
		{"invented records", Bucket{Start: quiet, Count: 4, State: StateComplete}, VerdictFail, func(r Report) bool { return len(r.SurplusBuckets) == 1 }},
		{"invented gap", Bucket{Start: quiet, State: StateGap}, VerdictFail, func(r Report) bool { return r.FalseGaps == 1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ledger := fixture()
			obs := observe(ledger)
			obs.Agents[0].Buckets = append(obs.Agents[0].Buckets, tc.bucket)
			rep := check(t, ledger, obs)
			if rep.Verdict != tc.verdict || !tc.check(rep) {
				t.Fatalf("verdict %s, report %+v", rep.Verdict, rep)
			}
		})
	}
}

// An agent the ledger does not know shows up as surplus records.
func TestUnknownAgentIsSurplus(t *testing.T) {
	ledger := fixture()
	obs := observe(ledger)
	obs.Agents = append(obs.Agents, ObservedAgent{Agent: 9, Buckets: []Bucket{{Start: t0, Count: 1, State: StateComplete}}})
	if rep := check(t, ledger, obs); rep.Verdict != VerdictFail || len(rep.SurplusBuckets) != 1 {
		t.Fatalf("verdict %s, surplus %v", rep.Verdict, rep.SurplusBuckets)
	}
}

func TestRequiredLatencyMustBeMeasured(t *testing.T) {
	ledger := fixture()
	noMarkers := slices.DeleteFunc(slices.Clone(ledger), func(r Record) bool { return r.Kind == KindMarker })
	for _, tc := range []struct {
		name   string
		ledger []Record
		paints []Paint
		want   string
	}{
		{"no paints", ledger, nil, "latency was not measured"},
		{"no markers", noMarkers, []Paint{}, "no markers to measure"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			obs := observe(tc.ledger)
			obs.Paints = tc.paints
			rep, err := Check(tc.ledger, obs, Options{RequireLatency: true})
			if err != nil {
				t.Fatal(err)
			}
			if rep.Verdict != VerdictFail || !slices.Contains(rep.Reasons, tc.want) {
				t.Fatalf("verdict %s, reasons %v; want %q", rep.Verdict, rep.Reasons, tc.want)
			}
		})
	}
}

// The report lists at most listCap request IDs and still counts all of them.
func TestLongListsAreCapped(t *testing.T) {
	const n = listCap + 50
	ledger := make([]Record, n)
	for i := range ledger {
		ledger[i] = Record{Seq: uint64(i + 1), RequestID: "r" + time.Duration(i).String(), EventTime: t0, Kind: KindValid, Status: 200, Appended: true}
	}
	obs := Observed{BucketSeconds: 5, Agents: []ObservedAgent{{Buckets: []Bucket{{Start: t0, State: StateComplete}}, RequestIDs: []string{}}}}
	rep := check(t, ledger, obs)
	if rep.Missing != n || len(rep.MissingIDs) > listCap {
		t.Fatalf("missing %d with %d listed, want %d with at most %d", rep.Missing, len(rep.MissingIDs), n, listCap)
	}
}

func TestReadLedgerNamesTheBrokenRecord(t *testing.T) {
	recs, err := ReadLedger(json.NewDecoder(strings.NewReader(`{"agent":1,"seq":1}` + "\n" + `{"agent":1,"seq":2}`)))
	if err != nil || len(recs) != 2 || recs[1].Seq != 2 {
		t.Fatalf("got %v, %v", recs, err)
	}
	if _, err := ReadLedger(json.NewDecoder(strings.NewReader(`{"agent":1}` + "\n" + `{"agent":"x"}`))); err == nil || !strings.Contains(err.Error(), "ledger record 2") {
		t.Fatalf("got %v, want record 2 named", err)
	}
}
