// Package delivery sends alert notifications from the durable outbox
// (T13.2). The scheduler enqueues one item per event and destination in
// the transaction that commits the event; workers claim due items, send
// each through the Sender of its destination's type and record every
// attempt. A notification reaches a destination at most once: an item
// whose send began and was never finished becomes uncertain and is not
// sent again, unless its channel's receiver drops a repeated idempotency
// key.
package delivery

import (
	"context"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// Outcome is what a send came to.
type Outcome int

const (
	// Success means the receiver accepted the notification.
	Success Outcome = iota
	// Retryable means the receiver did not take it and a later attempt
	// may succeed, such as a timeout, a 429 or a 5xx.
	Retryable
	// Permanent means no later attempt will succeed, such as a 4xx other
	// than 408 and 429, or a destination the channel cannot use.
	Permanent
)

func (o Outcome) String() string {
	switch o {
	case Success:
		return store.AttemptSuccess
	case Retryable:
		return store.AttemptRetryable
	default:
		return store.AttemptPermanent
	}
}

// Result is the outcome of one send.
type Result struct {
	Outcome Outcome
	// StatusCode is the receiver's HTTP status, 0 when there was none.
	StatusCode int
	// RetryAfter is how long the receiver asked to wait; zero when it did
	// not say.
	RetryAfter time.Duration
	// Err says what went wrong. It is redacted before it is stored or
	// logged, but a sender should not put the destination URL or a token
	// in it at all.
	Err error
}

// Message is one notification to send.
type Message struct {
	ItemID string
	// IdempotencyKey is the same on every attempt of the item; a channel
	// whose receiver supports it sends it (as an Idempotency-Key header
	// for a generic webhook, decided in T13.3).
	IdempotencyKey string
	// Attempt counts from 1.
	Attempt     int
	Destination store.Destination
	Event       store.AlertEvent
}

// Sender delivers notifications of one destination type. T13.3 adds the
// Discord, Telegram and webhook senders.
type Sender interface {
	Send(ctx context.Context, m Message) Result
}

// IdempotentSender is a Sender whose receiver drops a repeated idempotency
// key. Its uncertain items are sent again with the same key instead of
// being left for a person to check.
type IdempotentSender interface {
	Sender
	IdempotentReceipt() bool
}

func idempotent(s Sender) bool {
	i, ok := s.(IdempotentSender)
	return ok && i.IdempotentReceipt()
}
