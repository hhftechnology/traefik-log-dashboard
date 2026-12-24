package store

import (
	"context"
	"time"
)

// Alert history statuses (T13.4). An event's status sums up its outbox
// items: pending while any waits or retries, then uncertain while any send
// may or may not have arrived, then failed when any failed for good, then
// delivered when one arrived; skipped when it has no item that was not
// cancelled.
const (
	HistoryPending   = "pending"
	HistoryDelivered = "delivered"
	HistoryFailed    = "failed"
	HistoryUncertain = "uncertain"
	HistorySkipped   = "skipped"
)

// HistoryStatuses are the statuses an event can have, in precedence order.
var HistoryStatuses = []string{HistoryPending, HistoryUncertain, HistoryFailed, HistoryDelivered, HistorySkipped}

// HistoryStatusSQL is the SQL that sums up the outbox items o joined to an
// event (grouped by the event) into its history status. Both engines run it.
const HistoryStatusSQL = `CASE
	WHEN SUM(CASE WHEN o.state IN ('pending', 'in_flight', 'failed_retryable') THEN 1 ELSE 0 END) > 0 THEN 'pending'
	WHEN SUM(CASE WHEN o.state = 'uncertain' THEN 1 ELSE 0 END) > 0 THEN 'uncertain'
	WHEN SUM(CASE WHEN o.state = 'failed_permanent' THEN 1 ELSE 0 END) > 0 THEN 'failed'
	WHEN SUM(CASE WHEN o.state = 'succeeded' THEN 1 ELSE 0 END) > 0 THEN 'delivered'
	ELSE 'skipped' END`

// HistoryStatusRowSQL is the same status for one event e, from its items,
// without grouping, so a list can walk the events in index order and stop
// after a page. Both engines run it.
const HistoryStatusRowSQL = `CASE
	WHEN EXISTS (SELECT 1 FROM delivery_outbox o WHERE o.event_id = e.id
		AND o.state IN ('pending', 'in_flight', 'failed_retryable')) THEN 'pending'
	WHEN EXISTS (SELECT 1 FROM delivery_outbox o WHERE o.event_id = e.id AND o.state = 'uncertain') THEN 'uncertain'
	WHEN EXISTS (SELECT 1 FROM delivery_outbox o WHERE o.event_id = e.id AND o.state = 'failed_permanent') THEN 'failed'
	WHEN EXISTS (SELECT 1 FROM delivery_outbox o WHERE o.event_id = e.id AND o.state = 'succeeded') THEN 'delivered'
	ELSE 'skipped' END`

// HistoryCursor is the position after which the next page starts: the
// last event's creation time and ID.
type HistoryCursor struct {
	CreatedAt time.Time
	ID        string
}

// AlertHistoryQuery filters AlertHistory.List. Events come newest first.
type AlertHistoryQuery struct {
	// AgentIDs limits the events to these agents. Nil means every agent,
	// including deleted ones; an empty, non-nil list means none.
	AgentIDs []string
	// RuleID is the rule's ID, also after the rule was deleted.
	RuleID string
	// DestinationType keeps events with an item to a destination of this
	// type.
	DestinationType string
	// Status keeps events with this history status.
	Status string
	// From is inclusive and To exclusive; a zero value is unbounded.
	From, To time.Time
	After    *HistoryCursor
	// Limit zero means HistoryDefaultLimit.
	Limit int
}

// HistoryDelivery is an outbox item as history shows it: no URL, token or
// payload.
type HistoryDelivery struct {
	ItemID        string
	DestinationID string
	// DestinationFound is false after the destination was deleted; name,
	// type and target are then empty.
	DestinationFound bool
	DestinationName  string
	DestinationType  string
	// Target is the destination's redacted target.
	Target    string
	State     string
	Attempts  int
	LastError string // redacted, as the outbox keeps it
	// LastOutcome and LastStatusClass are those of the latest attempt;
	// empty before the first one.
	LastOutcome     string
	LastStatusClass string
	UpdatedAt       time.Time
}

// AlertHistoryEntry is a triggered alert with its deliveries in the rule's
// destination order.
type AlertHistoryEntry struct {
	Event AlertEvent
	// OriginRuleID is the rule that raised the event, kept after the rule
	// is deleted (Event.RuleID is then empty).
	OriginRuleID string
	Status       string
	Deliveries   []HistoryDelivery
}

// AlertHistoryStatsQuery selects what AlertHistory.Stats counts.
type AlertHistoryStatsQuery struct {
	// AgentIDs as in AlertHistoryQuery.
	AgentIDs []string
	// From is inclusive and To exclusive; zero From is unbounded.
	From, To time.Time
	// Since starts the last-24-hours count, which ends at To; it is
	// counted whatever From is.
	Since time.Time
}

// DeliveryCounts counts outbox items by outcome.
type DeliveryCounts struct {
	Total, Delivered, Failed, Uncertain, Pending, Cancelled int64
}

// Add counts n items in an outbox state.
func (c *DeliveryCounts) Add(state string, n int64) {
	c.Total += n
	switch state {
	case OutboxSucceeded:
		c.Delivered += n
	case OutboxPermanent:
		c.Failed += n
	case OutboxUncertain:
		c.Uncertain += n
	case OutboxCancelled:
		c.Cancelled += n
	default:
		c.Pending += n
	}
}

// AlertHistoryStats counts events by history status, and their items.
type AlertHistoryStats struct {
	Total, Delivered, Failed, Pending, Uncertain, Skipped int64
	// Last24h counts events from Since to To.
	Last24h    int64
	Deliveries DeliveryCounts
}

// Add counts n events of status.
func (s *AlertHistoryStats) Add(status string, n int64) {
	s.Total += n
	switch status {
	case HistoryDelivered:
		s.Delivered += n
	case HistoryFailed:
		s.Failed += n
	case HistoryPending:
		s.Pending += n
	case HistoryUncertain:
		s.Uncertain += n
	default:
		s.Skipped += n
	}
}

// Alert history page sizes: the default and v3's cap.
const (
	HistoryDefaultLimit = 50
	HistoryMaxLimit     = 500
)

// AlertHistory reads triggered alerts with their deliveries from the
// events and the delivery outbox, and prunes them (T13.4).
type AlertHistory interface {
	// List returns up to Limit events, newest first (creation time, then
	// ID, both descending), after the cursor.
	List(ctx context.Context, q AlertHistoryQuery) ([]AlertHistoryEntry, error)
	// Stats counts the events and items of the query.
	Stats(ctx context.Context, q AlertHistoryStatsQuery) (AlertHistoryStats, error)
	// Prune deletes up to limit events created before before, oldest
	// first, none of whose items still waits (pending, in flight or
	// retrying); their items and attempts go with them. It returns how
	// many events it deleted.
	Prune(ctx context.Context, before time.Time, limit int) (int, error)
}

// ValidateAlertHistoryQuery checks a query and applies the default limit.
func ValidateAlertHistoryQuery(q *AlertHistoryQuery) error {
	switch {
	case q.Limit == 0:
		q.Limit = HistoryDefaultLimit
	case q.Limit < 0 || q.Limit > HistoryMaxLimit+1: // one more than a page tells whether another follows
		return invalid("history limit %d", q.Limit)
	}
	if q.Status != "" {
		ok := false
		for _, s := range HistoryStatuses {
			ok = ok || s == q.Status
		}
		if !ok {
			return invalid("history status %q", q.Status)
		}
	}
	if !q.From.IsZero() && !q.To.IsZero() && !q.From.Before(q.To) {
		return invalid("history interval")
	}
	return nil
}
