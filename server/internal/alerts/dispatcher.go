package alerts

import (
	"context"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// Dispatcher takes the events an evaluation raises. Enqueue runs inside
// the transaction that commits the evaluation, so an event is kept exactly
// when the state that raised it is. delivery.Outbox, the default, also
// enqueues the event's notifications there; nothing is sent from inside
// the transaction.
type Dispatcher interface {
	Enqueue(ctx context.Context, tx store.AlertTx, ev store.AlertEvent) error
}

// EventLog keeps each event in the store and enqueues no notification.
// Tests that only look at events use it.
type EventLog struct{}

// Enqueue stores ev in tx.
func (EventLog) Enqueue(ctx context.Context, tx store.AlertTx, ev store.AlertEvent) error {
	_, err := tx.AddEvent(ctx, ev)
	return err
}
