package delivery

import (
	"math/rand/v2"
	"time"
)

// Retry defaults (proposed in the plan; owner review).
const (
	// DefaultBaseDelay is the wait after the first failed attempt.
	DefaultBaseDelay = 30 * time.Second
	// DefaultMaxDelay caps the wait between attempts.
	DefaultMaxDelay = 15 * time.Minute
	// DefaultMaxAttempts is how many sends an item gets before it fails
	// permanently.
	DefaultMaxAttempts = 8
)

// Backoff computes the wait before the next attempt: exponential from
// Base, doubled per attempt, capped at Max, with equal jitter (half the
// delay fixed, half random) so many items failing together do not retry
// together. A receiver's Retry-After is honored up to Max.
type Backoff struct {
	Base, Max time.Duration
	// Rand returns a number in [0, 1); nil uses math/rand/v2.
	Rand func() float64
}

// Delay is the wait after the attempt-th failed attempt (from 1).
func (b Backoff) Delay(attempt int, retryAfter time.Duration) time.Duration {
	base, maxD := b.Base, b.Max
	if base <= 0 {
		base = DefaultBaseDelay
	}
	if maxD <= 0 {
		maxD = DefaultMaxDelay
	}
	d := base
	for i := 1; i < attempt && d < maxD; i++ {
		d *= 2
	}
	d = min(d, maxD)
	r := b.Rand
	if r == nil {
		r = rand.Float64
	}
	d = d/2 + time.Duration(r()*float64(d/2))
	if retryAfter > d {
		d = min(retryAfter, maxD)
	}
	return d
}
