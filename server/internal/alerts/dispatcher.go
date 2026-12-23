package alerts

import (
	"context"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// Dispatcher takes the events an evaluation raises. Enqueue runs inside
// the transaction that commits the evaluation, so an event is kept exactly
// when the state that raised it is. The delivery outbox (T13.2) is the
// real one; it must not send from inside the transaction.
type Dispatcher interface {
	Enqueue(ctx context.Context, tx store.AlertTx, ev store.AlertEvent) error
}

// EventLog keeps each event in the store and sends nothing. It is the
// dispatcher until delivery (T13.2, T13.3) lands.
type EventLog struct{}

// Enqueue stores ev in tx.
func (EventLog) Enqueue(ctx context.Context, tx store.AlertTx, ev store.AlertEvent) error {
	_, err := tx.AddEvent(ctx, ev)
	return err
}
