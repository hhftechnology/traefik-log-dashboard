package delivery

import (
	"context"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// Outbox is the alert scheduler's dispatcher: it stores the event and one
// pending outbox item per enabled destination of its rule, all inside
// the transaction that commits the alert state change. It sends nothing;
// a Worker does, after the commit.
type Outbox struct{}

// Enqueue stores ev and its outbox items in tx.
func (Outbox) Enqueue(ctx context.Context, tx store.AlertTx, ev store.AlertEvent) error {
	ev, err := tx.AddEvent(ctx, ev)
	if err != nil {
		return err
	}
	_, err = tx.EnqueueDeliveries(ctx, ev)
	return err
}
