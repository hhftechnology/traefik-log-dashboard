package stream

import (
	"time"
)

// Subscriber is one reader of an agent's hub. It holds a position in the
// hub's ring, not a copy of the events, so the hub never waits for it: when
// it falls further behind than its buffer allows, its next read skips to the
// newest data and reports a gap, and a second overflow within the overflow
// window ends it. Its methods are safe to call from one goroutine besides
// the hub.
type Subscriber struct {
	h       *hub
	durable bool
	wake    chan struct{}
	done    chan struct{}

	// Guarded by h.mu.
	next        uint64 // seq of the next event to read
	expired     bool   // the resume cursor could not be honoured
	expiredSent bool   // a durable reader was told so
	endErr      error
	ended       bool
	overflowAt  time.Time
}

// Wake signals that events may be ready to read.
func (s *Subscriber) Wake() <-chan struct{} { return s.wake }

// Done closes when the hub ends this subscriber; Err then says why.
func (s *Subscriber) Done() <-chan struct{} { return s.done }

// Err is why the subscriber ended: ErrAgentRemoved, ErrShutdown or the
// agent's error.
func (s *Subscriber) Err() error {
	s.h.mu.Lock()
	defer s.h.mu.Unlock()
	return s.endErr
}

// Close leaves the hub. It is safe to call more than once.
func (s *Subscriber) Close() { s.h.remove(s) }

// notify wakes the reader without ever blocking. h.mu is held.
func (s *Subscriber) notify() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// end ends the subscriber with err. h.mu is held.
func (s *Subscriber) end(err error) {
	if s.ended {
		return
	}
	s.ended, s.endErr = true, err
	close(s.done)
}

// start reports where the subscriber starts: the hub's epoch, the seq it
// has read up to, and whether its resume cursor had expired.
func (s *Subscriber) start() (epoch, seq uint64, expired bool) {
	s.h.mu.Lock()
	defer s.h.mu.Unlock()
	return s.h.epoch, s.next - 1, s.expired
}

// overflow describes the records a subscriber skipped.
type overflow struct {
	gap  event // a buffer_overflow gap event
	slow bool  // the second overflow within the window: end the subscriber
}

// read copies up to len(buf) events after the subscriber's position into
// buf. When the subscriber fell behind its buffer, it gets no events but an
// overflow, and its position moves to the newest data.
func (s *Subscriber) read(buf []event) ([]event, *overflow) {
	h := s.h
	o := h.hs.o
	h.mu.Lock()
	defer h.mu.Unlock()
	if s.next > h.last {
		return buf[:0], nil
	}
	// A durable reader may fall as far behind as the replay window holds:
	// it only skips records the window no longer has. Others skip once
	// they are past their own, smaller buffer.
	behind := s.next < h.first
	if !behind && !s.durable {
		// One event larger than the byte bound still goes through.
		lag := h.last - s.next + 1
		lagBytes := h.at(h.last).cum - h.cumBefore(s.next)
		behind = lag > uint64(o.BufferEvents) || lag > 1 && lagBytes > uint64(o.BufferBytes) //nolint:gosec // positive settings
	}
	if behind {
		ov := &overflow{gap: h.skipped(s.next)}
		ov.gap.restart = h.restart >= s.next // it was among the skipped events
		now := o.Now()
		ov.slow = !s.overflowAt.IsZero() && now.Sub(s.overflowAt) < o.OverflowWindow
		s.overflowAt = now
		s.next = h.last + 1
		h.gapsSent++
		return buf[:0], ov
	}
	out := buf[:0]
	for s.next <= h.last && len(out) < cap(buf) {
		out = append(out, *h.at(s.next))
		s.next++
	}
	return out, nil
}

// skipped builds the gap report for the events from seq to the newest.
// Events already dropped from the ring count without times or source.
// h.mu is held.
func (h *hub) skipped(seq uint64) event {
	var g gapBody
	var count int64
	var src *logSource
	mixed := false
	if seq < h.first {
		count = int64(h.first - seq) //nolint:gosec // bounded by the ring's history
		mixed = true
		seq = h.first
	}
	for ; seq <= h.last; seq++ {
		ev := h.at(seq)
		if ev.kind != kindLog {
			continue
		}
		count++
		if ev.at != "" {
			if g.From == nil {
				g.From = &ev.at
			}
			g.To = &ev.at
		}
		switch {
		case src == nil:
			src = ev.source
		case *src != *ev.source:
			mixed = true
		}
	}
	if !mixed {
		g.Source = src
	}
	g.ApproxCount = &count
	return gapEventBody("buffer_overflow", g)
}
