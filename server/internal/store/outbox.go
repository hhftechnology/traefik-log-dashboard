package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"time"
)

// Delivery outbox item states (T13.2). An item is one notification of one
// alert event to one destination:
//
//	pending ──claim──▶ in_flight ──▶ succeeded
//	   ▲                  │  ├──▶ failed_retryable ──(due)──▶ claimed again
//	   │                  │  ├──▶ failed_permanent
//	   └──lease expired,──┘  └──lease expired after a send began──▶ uncertain
//	      no send begun
//
// Items of a deleted rule, or of a destination that is deleted or
// disabled, that still wait are cancelled.
const (
	OutboxPending   = "pending"
	OutboxInFlight  = "in_flight"
	OutboxSucceeded = "succeeded"
	OutboxRetryable = "failed_retryable"
	OutboxPermanent = "failed_permanent"
	OutboxUncertain = "uncertain"
	OutboxCancelled = "cancelled"
)

// Delivery attempt outcomes.
const (
	AttemptSuccess   = "success"
	AttemptRetryable = "retryable"
	AttemptPermanent = "permanent"
	AttemptUncertain = "uncertain"
)

// OutboxItem is one notification of one event to one destination. The
// item is created in the transaction that commits the event, and its
// idempotency key is the same on every attempt.
type OutboxItem struct {
	ID            string
	EventID       string
	RuleID        string // the rule that raised the event; kept after it is deleted
	AgentID       string
	DestinationID string
	WindowEnd     time.Time
	// IdempotencyKey is derived from the rule, agent, window and
	// destination; a channel that supports it sends it to the receiver.
	IdempotencyKey string
	State          string
	// Attempts counts the sends begun.
	Attempts      int
	NextAttemptAt time.Time
	LeaseOwner    string
	LeaseExpires  time.Time
	// Sending is true once a send began under the current lease.
	Sending bool
	// LastError is the redacted error of the last attempt, or why the
	// item was cancelled or expired. Never a URL, token or payload.
	LastError string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// DeliveryAttempt is one send of an outbox item.
type DeliveryAttempt struct {
	ItemID     string
	Attempt    int
	StartedAt  time.Time
	FinishedAt time.Time
	Outcome    string // AttemptSuccess, AttemptRetryable, AttemptPermanent or AttemptUncertain
	// StatusClass is "2xx", "3xx", "4xx", "5xx", "timeout", "network",
	// "canceled", "lease_expired" or "none"; never a URL.
	StatusClass string
	// Error is redacted: no URL, token or payload.
	Error string
}

// OutboxClaim asks for due items.
type OutboxClaim struct {
	Owner string
	Now   time.Time
	// Lease is how long the claim holds before a sweep takes it back.
	Lease time.Duration
	Limit int
	// Types are the destination types the claimer can send; none means
	// nothing is claimed.
	Types []string
}

// ClaimedItem is a claimed item with what its send needs.
type ClaimedItem struct {
	Item        OutboxItem
	Destination Destination
	Event       AlertEvent
}

// OutboxFinish records the outcome of a send.
type OutboxFinish struct {
	ID    string
	Owner string
	// State is OutboxSucceeded, OutboxRetryable, OutboxPermanent or
	// OutboxUncertain.
	State string
	// NextAttemptAt is when a retryable item is due again.
	NextAttemptAt time.Time
	Attempt       DeliveryAttempt
}

// SweepResult counts what a sweep changed.
type SweepResult struct {
	Released  int64 // leases that expired before a send began, back to pending
	Uncertain int64 // leases that expired after a send began
	Cancelled int64 // waiting items of a deleted rule or a deleted or disabled destination
	Expired   int64 // waiting items older than the maximum age, failed permanently
}

// OutboxQuery filters Outbox.List. Limit zero means 100.
type OutboxQuery struct {
	EventID string
	RuleID  string
	State   string
	Limit   int
}

// Outbox stores alert notifications until they are delivered (T13.2).
// Enqueueing happens through AlertTx, in the transaction of the alert
// state change that raised the event.
type Outbox interface {
	// Claim leases up to Limit due items (pending, or failed_retryable
	// whose next attempt is due) of enabled destinations of the given
	// types: at most one per destination, and none of a destination that
	// already has an item in flight. Two claimers never get one item.
	Claim(ctx context.Context, c OutboxClaim) ([]ClaimedItem, error)
	// Begin marks a claimed item as sending and counts the attempt,
	// returning its number. ErrConflict when owner no longer holds it.
	Begin(ctx context.Context, id, owner string, now time.Time) (int, error)
	// Finish records an attempt and the item's new state. It also
	// settles an item a sweep marked uncertain while owner was sending.
	// ErrConflict when owner no longer holds it.
	Finish(ctx context.Context, f OutboxFinish) error
	// Release returns owner's claimed items that have not begun sending
	// to pending.
	Release(ctx context.Context, owner string, now time.Time) (int64, error)
	// Sweep takes back expired leases, cancels waiting items of deleted
	// rules or of deleted or disabled destinations, and fails waiting
	// items created before now-maxAge (zero means no limit).
	Sweep(ctx context.Context, now time.Time, maxAge time.Duration) (SweepResult, error)
	// Requeue makes an uncertain item pending again, for a channel whose
	// receiver drops a repeated idempotency key. ErrNotFound when the
	// item is not uncertain.
	Requeue(ctx context.Context, id string, now time.Time) error
	// List returns items, oldest first.
	List(ctx context.Context, q OutboxQuery) ([]OutboxItem, error)
	// Attempts returns an item's attempts, first first.
	Attempts(ctx context.Context, itemID string) ([]DeliveryAttempt, error)
}

// IdempotencyKey is the key of the notification of a rule's window on an
// agent to a destination.
func IdempotencyKey(ruleID, agentID string, windowEnd time.Time, destinationID string) string {
	h := sha256.Sum256([]byte(ruleID + "\x00" + agentID + "\x00" + strconv.FormatInt(windowEnd.UnixMilli(), 10) +
		"\x00" + destinationID))
	return "tld-" + hex.EncodeToString(h[:16])
}

// ValidateOutboxFinish checks a finish before it is stored.
func ValidateOutboxFinish(f OutboxFinish) error {
	switch f.State {
	case OutboxSucceeded, OutboxRetryable, OutboxPermanent, OutboxUncertain:
	default:
		return invalid("outbox finish state %q", f.State)
	}
	switch f.Attempt.Outcome {
	case AttemptSuccess, AttemptRetryable, AttemptPermanent, AttemptUncertain:
	default:
		return invalid("attempt outcome %q", f.Attempt.Outcome)
	}
	if f.ID == "" || f.Owner == "" {
		return invalid("outbox finish needs an item and an owner")
	}
	return nil
}

// ValidateOutboxClaim checks a claim.
func ValidateOutboxClaim(c OutboxClaim) error {
	if c.Owner == "" || c.Lease <= 0 || c.Limit <= 0 {
		return invalid("outbox claim needs an owner, a lease and a limit")
	}
	return nil
}
