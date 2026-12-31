package ingest

import (
	"maps"
	"slices"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/stream"
)

// position is how far one source was ingested.
type position struct {
	gen, off, seq int64
}

// ahead reports whether a record at gen and off comes after p. A new
// generation is accepted only forward.
func (p position) ahead(gen, off int64) bool {
	return gen > p.gen || gen == p.gen && off > p.off
}

// progress is one agent's committed position and the batch being built on
// top of it. Nothing in the batch counts until commit succeeds.
type progress struct {
	cursor    string
	committed map[string]position

	pending       map[string]position
	pendingCursor string
	records       []Record
	gaps          []store.IngestGap
	openGaps      int // gaps at the end of gaps still waiting for a ToCursor
	// untimed lists the gaps that came without times and wait for the
	// next record's time to close their range.
	untimed []int
	// seenAt is the newest record time read so far, never after the
	// time it was read; zero until a record with a time has been read.
	seenAt     time.Time
	firstAt    time.Time
	duplicates int64
	// restart: the pending batch replaces every stored position.
	restart bool
	// unordered: the feed began at the oldest event its hub held, not after
	// the cursor, so it may repeat events from before the committed position.
	unordered bool
}

func newProgress(st store.IngestState) *progress {
	p := &progress{cursor: st.Cursor, committed: map[string]position{}, pending: map[string]position{}}
	for _, r := range st.Progress {
		p.committed[r.Source] = position{gen: r.Generation, off: r.Offset, seq: r.Seq}
	}
	return p
}

// at returns the source's position with the pending batch applied.
func (p *progress) at(source string) (position, bool) {
	if v, ok := p.pending[source]; ok {
		return v, true
	}
	v, ok := p.committed[source]
	return v, ok
}

// lastCursor is the newest agent cursor seen, pending or committed.
func (p *progress) lastCursor() string {
	if p.pendingCursor != "" {
		return p.pendingCursor
	}
	return p.cursor
}

// add takes one item into the pending batch. now is when it was read.
func (p *progress) add(it stream.Item, now time.Time) {
	if it.AgentCursor != "" {
		p.setCursor(it.AgentCursor)
	}
	switch it.Kind {
	case stream.ItemRecord:
		p.recordTime(it.At, now)
		cur, ok := p.at(it.Source.ID)
		if ok && it.Source.Generation < cur.gen && !p.unordered {
			// Events come in the agent's order, so an older generation is
			// not a repeat: the agent began to count anew. Its records were
			// refused for good before, with the cursor moving past them.
			delete(p.committed, it.Source.ID)
			delete(p.pending, it.Source.ID)
			p.restart = true
			cur, ok = position{}, false
		}
		if ok && !cur.ahead(it.Source.Generation, it.Offset) {
			p.duplicates++
			return
		}
		p.unordered = false
		p.pending[it.Source.ID] = position{gen: it.Source.Generation, off: it.Offset, seq: cur.seq + 1}
		p.records = append(p.records, Record{Source: it.Source, Offset: it.Offset, Record: it.Record})
		p.started(now)
	case stream.ItemGap:
		if it.Restart {
			clear(p.committed)
			clear(p.pending)
			p.restart = true
			p.unordered = false
		} else if it.GapReason == store.GapCursorExpired {
			p.unordered = true
		}
		from, to := it.GapFrom, it.GapTo
		untimed := from.IsZero() && to.IsZero()
		if untimed {
			// The lost records came after the newest record read and
			// before now: file the gap there, not at the time it was
			// read, which is later when ingestion runs behind. The next
			// record's time narrows its end.
			from, to = now, now
			if !p.seenAt.IsZero() {
				from = p.seenAt
			}
		}
		if from.IsZero() {
			from = now
		}
		if to.IsZero() || to.Before(from) {
			to = from
		}
		if untimed {
			p.untimed = append(p.untimed, len(p.gaps))
		}
		p.gaps = append(p.gaps, store.IngestGap{Source: it.GapSource, FromCursor: p.lastCursor(),
			Reason: it.GapReason, FirstAt: from.UTC(), LastAt: to.UTC()})
		p.openGaps++
		p.started(now)
	case stream.ItemCheckpoint:
		p.started(now)
	}
}

// recordTime notes a record's time, read at now: it closes the range of
// the gaps that came without times and moves seenAt forward. A time after
// now is taken as now, so a wrong clock can't file a gap in the future.
func (p *progress) recordTime(at, now time.Time) {
	if at.IsZero() {
		return
	}
	at = at.UTC()
	if at.After(now) {
		at = now.UTC()
	}
	for _, i := range p.untimed {
		g := &p.gaps[i]
		switch {
		case at.Before(g.FirstAt):
			// Nothing earlier was known: the records were lost before
			// this one.
			g.FirstAt = at
		case at.Before(g.LastAt):
			g.LastAt = at
		}
	}
	p.untimed = p.untimed[:0]
	if at.After(p.seenAt) {
		p.seenAt = at
	}
}

// setCursor moves the pending cursor and closes the gaps that waited for
// the first cursor after them.
func (p *progress) setCursor(c string) {
	for i := len(p.gaps) - p.openGaps; i < len(p.gaps); i++ {
		p.gaps[i].ToCursor = c
	}
	p.openGaps = 0
	p.pendingCursor = c
}

func (p *progress) started(now time.Time) {
	if p.firstAt.IsZero() {
		p.firstAt = now
	}
}

// due reports whether the pending batch has anything to commit.
func (p *progress) due() bool {
	return len(p.records) > 0 || len(p.gaps) > 0 || p.pendingCursor != "" && p.pendingCursor != p.cursor
}

// batch builds what Commit stores, sources in a stable order.
func (p *progress) batch(agentID string) (store.IngestBatch, *Batch) {
	b := store.IngestBatch{AgentID: agentID, Restart: p.restart, Gaps: p.gaps}
	progress := p.pending
	if p.restart {
		// The stored rows are replaced as a whole: keep the other sources'.
		b.After = p.cursor
		progress = maps.Clone(p.committed)
		maps.Copy(progress, p.pending)
	}
	if p.pendingCursor != p.cursor {
		b.Cursor = p.pendingCursor
	}
	for _, src := range slices.Sorted(maps.Keys(progress)) {
		v := progress[src]
		b.Progress = append(b.Progress, store.IngestProgress{Source: src, Generation: v.gen, Offset: v.off, Seq: v.seq})
	}
	return b, &Batch{AgentID: agentID, Records: p.records, Gaps: p.gaps}
}

// committedBatch makes the pending batch the committed position.
func (p *progress) committedBatch() {
	maps.Copy(p.committed, p.pending)
	if p.pendingCursor != "" {
		p.cursor = p.pendingCursor
	}
	p.reset()
}

// reset drops the pending batch.
func (p *progress) reset() {
	clear(p.pending)
	p.pendingCursor = ""
	p.records, p.gaps, p.openGaps, p.untimed = nil, nil, 0, nil
	p.firstAt = time.Time{}
	p.restart = false
}
