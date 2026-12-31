package agentclient

import (
	"context"
	"math/rand/v2"
	"net/url"
	"strconv"
	"time"
)

// OpenLogStream opens the agent's v1 log stream (GET /api/v1/logs/stream).
// resume is an agent cursor, sent as Last-Event-ID; empty starts at the
// agent's tail rule with tail records of history (0: live only). The frames
// follow api/events/ with the agent's own agentId and cursors, and log
// events carry an extra historical field. Close the stream when done.
//
// A cursor the agent no longer accepts is answered 400 with Code
// cursor_invalid; a stale one opens the stream with an error and a gap
// event of reason cursor_expired.
func (c *Client) OpenLogStream(ctx context.Context, resume string, tail int) (*Stream, error) {
	q := url.Values{"tail": {strconv.Itoa(max(tail, 0))}}
	return c.openStream(ctx, "/api/v1/logs/stream", q, resume)
}

// Backoff spaces reconnection attempts: exponential from Min to Max with
// jitter, so many dashboards do not retry in step. Once at Max an attempt
// waits at least Max, so repeated failures stay at or under one attempt per
// Max. The zero value takes 1 s and 1 min. It is not safe for concurrent
// use.
type Backoff struct {
	Min, Max time.Duration
	// Rand returns a number in [0, 1); nil means math/rand/v2.
	Rand func() float64
	n    int
}

// Next returns the wait before the next attempt and counts the attempt.
func (b *Backoff) Next() time.Duration {
	lo, hi := b.Min, b.Max
	if lo <= 0 {
		lo = time.Second
	}
	if hi < lo {
		hi = max(time.Minute, lo)
	}
	r := rand.Float64
	if b.Rand != nil {
		r = b.Rand
	}
	d := lo
	for i := 0; i < b.n && d < hi; i++ {
		d *= 2
	}
	b.n++
	if d >= hi {
		// At the cap: never sooner than Max, up to a fifth later.
		return hi + time.Duration(r()*float64(hi)/5)
	}
	// Below the cap: within a fifth either side.
	return d - d/5 + time.Duration(r()*float64(d)*2/5)
}

// Reset starts over from Min, after an attempt that worked.
func (b *Backoff) Reset() { b.n = 0 }

// Attempts is the number of waits since the last Reset.
func (b *Backoff) Attempts() int { return b.n }
