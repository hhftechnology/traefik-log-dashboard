package stream

import (
	"encoding/json"
	"time"
)

// ItemKind tells what a durable reader's item is.
type ItemKind uint8

// Item kinds.
const (
	// ItemRecord is one log record.
	ItemRecord ItemKind = iota + 1
	// ItemCheckpoint carries only the agent cursor reached.
	ItemCheckpoint
	// ItemGap reports records the reader will never see.
	ItemGap
)

// Source names one log file of an agent and its generation.
type Source struct {
	ID         string
	Path       string
	Generation int64
}

// Item is one entry a durable reader takes from the hub. Its byte slices
// are shared with the hub and must not be changed.
type Item struct {
	Kind ItemKind
	// AgentCursor is the agent's resume position after a record or
	// checkpoint; "" when the agent sent none.
	AgentCursor string
	// Record fields.
	Source Source
	Offset int64
	Record json.RawMessage
	// At is the record's own time, zero when it carries none or one that
	// can't be read.
	At time.Time
	// Gap fields. GapSource is empty when the gap spans several sources;
	// GapFrom and GapTo are the records' times when known.
	GapReason      string
	GapSource      string
	GapFrom, GapTo time.Time
	GapApproxCount int64
	// Restart is set on a gap after which the agent's sources are read
	// anew: positions reached before it say nothing about records after it.
	Restart bool
}

// ReadItems is the durable reader's form of the stream: it copies up to
// len(buf) items after the subscriber's position into buf. A subscriber
// whose resume position had expired gets a cursor_expired gap first. One
// that fell behind its buffer gets a buffer_overflow gap and moves to the
// newest data; a durable subscriber is never ended for being slow.
func (s *Subscriber) ReadItems(buf []Item) []Item {
	out := buf[:0]
	if cap(buf) == 0 {
		return out
	}
	s.h.mu.Lock()
	expired := s.expired && !s.expiredSent
	s.expiredSent = s.expired
	s.h.mu.Unlock()
	if expired {
		out = append(out, Item{Kind: ItemGap, GapReason: "cursor_expired"})
	}
	evs := make([]event, cap(buf)-len(out))
	evs, ov := s.read(evs)
	if ov != nil {
		return append(out, gapItem(ov.gap))
	}
	for i := range evs {
		ev := &evs[i]
		switch ev.kind {
		case kindLog:
			it := Item{Kind: ItemRecord, AgentCursor: ev.cursor, Offset: ev.offset,
				Record: json.RawMessage(ev.body[ev.recordAt : len(ev.body)-1])}
			if ev.at != "" {
				it.At, _ = time.Parse(time.RFC3339Nano, ev.at)
			}
			if ev.source != nil {
				it.Source = Source{ID: ev.source.ID, Path: ev.source.Path, Generation: ev.source.Generation}
			}
			out = append(out, it)
		case kindCheckpoint:
			if ev.cursor != "" {
				out = append(out, Item{Kind: ItemCheckpoint, AgentCursor: ev.cursor})
			}
		case kindGap:
			out = append(out, gapItem(*ev))
		}
	}
	return out
}

// gapItem turns a gap event of the ring into an item.
func gapItem(ev event) Item {
	it := Item{Kind: ItemGap, GapReason: ev.reason, Restart: ev.restart}
	var g gapBody
	if len(ev.body) > 1 && json.Unmarshal(append([]byte{'{'}, ev.body[1:]...), &g) == nil {
		if g.Source != nil {
			it.GapSource = g.Source.ID
		}
		if g.From != nil {
			it.GapFrom, _ = time.Parse(time.RFC3339Nano, *g.From)
		}
		if g.To != nil {
			it.GapTo, _ = time.Parse(time.RFC3339Nano, *g.To)
		}
		if g.ApproxCount != nil {
			it.GapApproxCount = *g.ApproxCount
		}
	}
	return it
}
