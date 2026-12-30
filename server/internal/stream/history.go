package stream

import (
	"context"
	"log/slog"
	"strconv"
	"time"
)

// historyTimeout bounds how long a stream reads recent records before it
// goes on with new ones.
const historyTimeout = 20 * time.Second

// sentHistory is the newest record sent as history, by log file and
// generation. The hub and the history are read over two agent streams, so
// a record can come over both; offsets only grow within a generation.
type sentHistory map[logSource]int64

func (m sentHistory) add(ev *event) { m[*ev.source] = max(m[*ev.source], ev.offset) }

// has reports whether the history already covered a record of the hub.
func (m sentHistory) has(ev *event) bool {
	last, ok := m[*ev.source]
	return ok && ev.offset <= last
}

// history sends the agent's recent records before the hub's. The
// subscription is already open, and the agent fixes where its history ends
// after that, so every record is in the history, in the hub or in both,
// and drain leaves out the ones sent here.
//
// Its frames carry the cursor of the subscription's start: a client that
// reconnects halfway goes on with new records and never gets an old one as
// new. The records are best effort: when the agent can't send them the
// stream goes on without. Only a failed write to the client is an error.
func (s *session) history(ctx context.Context, at uint64) error {
	ctx, cancel := context.WithTimeout(ctx, historyTimeout)
	defer cancel()
	src, err := s.open(ctx, "", s.tail)
	if err != nil {
		s.historyFailed(ctx, err)
		return nil
	}
	defer func() { _ = src.Close() }()

	s.sent = sentHistory{}
	id := s.cursor(at)
	pending := 0
	for {
		select {
		case <-s.changed:
			// The caller's access may have ended: run checks it next.
			return s.flush()
		case <-s.o.Done:
			return s.flush()
		default:
		}
		f, err := src.Next()
		if err != nil {
			s.historyFailed(ctx, err)
			return s.flush()
		}
		switch {
		case f.IsComment():
			continue
		case f.Event != "log":
			// The agent's first checkpoint, or anything else that is not a
			// record, ends the history.
			return s.flush()
		}
		ev, err := logEvent(s.agentID, f.Data)
		if err != nil {
			s.historyFailed(ctx, err)
			return s.flush()
		}
		if pending == 0 {
			s.arm()
		}
		s.seq++
		s.raw("log", id, `{"seq":`+strconv.FormatInt(s.seq, 10), ev.body)
		s.sent.add(&ev)
		if pending++; pending == batchEvents {
			pending = 0
			if err := s.flush(); err != nil {
				return err
			}
		}
	}
}

func (s *session) historyFailed(ctx context.Context, err error) {
	s.o.Logger.LogAttrs(ctx, slog.LevelWarn, "recent records not read",
		slog.String("request_id", s.reqID), slog.String("agent_id", s.agentID),
		slog.String("error", err.Error()))
}
