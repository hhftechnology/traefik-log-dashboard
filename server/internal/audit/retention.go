package audit

import (
	"context"
	"log/slog"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// DefaultRetention is how long audit events are kept unless
// DASHBOARD_AUDIT_RETENTION says otherwise.
const DefaultRetention = 365 * 24 * time.Hour

// Pruning cadence: every PruneEvery, events older than the retention are
// deleted in batches of PruneBatch, with a short pause between batches so
// writers are never held up for long.
const (
	PruneEvery = time.Hour
	PruneBatch = 1000
	pruneMax   = 1000 // batches in one run, so a run always ends
	pausePrune = 50 * time.Millisecond
)

// Pruner deletes audit events older than the retention.
type Pruner struct {
	Store     store.Audit
	Retention time.Duration // zero means DefaultRetention
	Now       func() time.Time
	Logger    *slog.Logger
}

// Run prunes shortly after start, then every PruneEvery until ctx ends.
func (p *Pruner) Run(ctx context.Context) {
	t := time.NewTimer(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if _, err := p.Prune(ctx); err != nil && ctx.Err() == nil {
			p.logger().Warn("old audit events could not be deleted", "err", err)
		}
		t.Reset(PruneEvery)
	}
}

// Prune deletes the events older than the retention, in bounded batches,
// and returns how many it deleted.
func (p *Pruner) Prune(ctx context.Context) (int64, error) {
	retention := p.Retention
	if retention <= 0 {
		retention = DefaultRetention
	}
	now := time.Now
	if p.Now != nil {
		now = p.Now
	}
	cutoff := now().UTC().Add(-retention)
	var total int64
	for range pruneMax {
		n, err := p.Store.PruneOlderThan(ctx, cutoff, PruneBatch)
		total += n
		if err != nil || n < PruneBatch {
			if total > 0 {
				p.logger().Debug("old audit events deleted", "count", total)
			}
			return total, err
		}
		select {
		case <-ctx.Done():
			return total, ctx.Err()
		case <-time.After(pausePrune):
		}
	}
	return total, nil
}

func (p *Pruner) logger() *slog.Logger {
	if p.Logger == nil {
		return slog.New(slog.DiscardHandler)
	}
	return p.Logger
}
