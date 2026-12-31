package ingest

import (
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/stream"
)

var gapT0 = time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)

func record(off int64, at time.Time) stream.Item {
	return stream.Item{Kind: stream.ItemRecord, Source: stream.Source{ID: "s", Path: "/l", Generation: 1},
		Offset: off, Record: []byte(`{}`), At: at}
}

func untimedGap() stream.Item { return stream.Item{Kind: stream.ItemGap, GapReason: store.GapRotated} }

// TestGapWithoutTimesFiledBetweenRecords: a gap the agent reports without
// times is filed between the newest record read before it and the first
// record after it, not at the time ingestion reads it, which is later when
// ingestion runs behind. Without a record after it in the batch, it runs
// to the time it was read.
func TestGapWithoutTimesFiledBetweenRecords(t *testing.T) {
	read := gapT0.Add(90 * time.Second) // ingestion runs 90 s behind
	cases := []struct {
		name          string
		items         []stream.Item
		first, last   time.Time
		stillWaitsEnd bool
	}{
		{name: "between records",
			items: []stream.Item{record(1, gapT0.Add(14*time.Second)), record(2, gapT0.Add(15*time.Second)), untimedGap(),
				record(3, gapT0.Add(25*time.Second))},
			first: gapT0.Add(15 * time.Second), last: gapT0.Add(25 * time.Second)},
		{name: "no record after it yet",
			items: []stream.Item{record(1, gapT0.Add(15*time.Second)), untimedGap()},
			first: gapT0.Add(15 * time.Second), last: read, stillWaitsEnd: true},
		{name: "no record before it",
			items: []stream.Item{untimedGap(), record(1, gapT0.Add(25*time.Second))},
			first: gapT0.Add(25 * time.Second), last: read},
		{name: "record without a time leaves the range open",
			items: []stream.Item{record(1, gapT0.Add(15*time.Second)), untimedGap(), record(2, time.Time{}),
				record(3, gapT0.Add(30*time.Second))},
			first: gapT0.Add(15 * time.Second), last: gapT0.Add(30 * time.Second)},
		{name: "record time after now counts as now",
			items: []stream.Item{record(1, gapT0.Add(15*time.Second)), untimedGap(), record(2, read.Add(time.Hour))},
			first: gapT0.Add(15 * time.Second), last: read},
		{name: "agent times are kept",
			items: []stream.Item{record(1, gapT0.Add(15*time.Second)),
				{Kind: stream.ItemGap, GapReason: store.GapRotated, GapFrom: gapT0.Add(16 * time.Second), GapTo: gapT0.Add(20 * time.Second)},
				record(2, gapT0.Add(25*time.Second))},
			first: gapT0.Add(16 * time.Second), last: gapT0.Add(20 * time.Second)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := newProgress(store.IngestState{})
			for _, it := range c.items {
				p.add(it, read)
			}
			if len(p.gaps) != 1 {
				t.Fatalf("%d gaps, want 1", len(p.gaps))
			}
			g := p.gaps[0]
			if !g.FirstAt.Equal(c.first) || !g.LastAt.Equal(c.last) {
				t.Fatalf("gap %s to %s, want %s to %s", g.FirstAt.Format(time.TimeOnly), g.LastAt.Format(time.TimeOnly),
					c.first.Format(time.TimeOnly), c.last.Format(time.TimeOnly))
			}
			if (len(p.untimed) > 0) != c.stillWaitsEnd {
				t.Fatalf("gap still waits for a record: %v, want %v", len(p.untimed) > 0, c.stillWaitsEnd)
			}
		})
	}
}

// TestGapTimeSurvivesCommit: the newest record time read is kept across
// committed batches, so a gap in a later batch is still filed after it.
func TestGapTimeSurvivesCommit(t *testing.T) {
	read := gapT0.Add(2 * time.Minute)
	p := newProgress(store.IngestState{})
	p.add(record(1, gapT0.Add(40*time.Second)), read)
	p.committedBatch()
	p.add(untimedGap(), read)
	if g := p.gaps[0]; !g.FirstAt.Equal(gapT0.Add(40*time.Second)) || !g.LastAt.Equal(read) {
		t.Fatalf("gap %s to %s, want 10:00:40 to %s", g.FirstAt.Format(time.TimeOnly), g.LastAt.Format(time.TimeOnly), read.Format(time.TimeOnly))
	}
}

func recordOf(source string, gen, off int64) stream.Item {
	it := record(off, gapT0)
	it.Source.ID, it.Source.Generation = source, gen
	return it
}

// TestOlderGeneration: in the agent's order an older generation is a new
// count and replaces only that source's position. In a feed that began at
// the hub's oldest event it may be a repeat, until a record is new.
func TestOlderGeneration(t *testing.T) {
	stored := store.IngestState{Cursor: "c", Progress: []store.IngestProgress{
		{Source: "a", Generation: 4, Offset: 100, Seq: 9}, {Source: "b", Generation: 2, Offset: 50, Seq: 5}}}

	p := newProgress(stored)
	p.add(recordOf("a", 1, 10), gapT0)
	p.add(recordOf("a", 1, 10), gapT0)
	p.add(recordOf("b", 2, 50), gapT0)
	b, got := p.batch("agent")
	if len(got.Records) != 1 || p.duplicates != 2 || !b.Restart || b.After != "c" || len(b.Progress) != 2 ||
		b.Progress[0].Generation != 1 || b.Progress[0].Offset != 10 || b.Progress[1].Offset != 50 || b.Progress[1].Seq != 5 {
		t.Fatalf("batch = %+v with %d records, %d repeats", b, len(got.Records), p.duplicates)
	}

	p = newProgress(stored)
	p.add(stream.Item{Kind: stream.ItemGap, GapReason: store.GapCursorExpired}, gapT0)
	p.add(recordOf("a", 3, 70), gapT0)
	p.add(recordOf("a", 4, 100), gapT0)
	if b, got := p.batch("agent"); len(got.Records) != 0 || b.Restart {
		t.Fatalf("repeated records were taken: %+v", b)
	}
	p.add(recordOf("a", 4, 110), gapT0)
	p.add(recordOf("a", 1, 10), gapT0)
	if b, got := p.batch("agent"); len(got.Records) != 2 || !b.Restart {
		t.Fatalf("batch = %+v with %d records, want the new count", b, len(got.Records))
	}
}
