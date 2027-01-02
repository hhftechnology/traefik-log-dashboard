package app

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/analytics"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// retentionSlot holds the retention settings, built once the store has
// opened. Until then the retention operations answer 503.
type retentionSlot struct {
	svc atomic.Pointer[retentionService]
}

func (r *retentionSlot) get() httpapi.RetentionService {
	if s := r.svc.Load(); s != nil {
		return s
	}
	return nil
}

// retentionService is the stored retention settings with the summaries
// they apply to.
type retentionService struct {
	*analytics.RetentionSettings
	sums store.Summaries
	now  func() time.Time
}

func (r *retentionService) Oldest(ctx context.Context, ret analytics.Retention) (map[store.SummaryLevel]time.Time, error) {
	return analytics.OldestAvailable(ctx, r.sums, ret, r.now())
}

// retentionSettings builds the retention settings of s, with the values
// the environment fixes.
func (a *App) retentionSettings(s store.Store) *analytics.RetentionSettings {
	env := a.cfg.Retention()
	return &analytics.RetentionSettings{Store: s.Settings(),
		Fixed: analytics.Retention{Minute: env.Minute, Hour: env.Hour, Day: env.Day, AlertHistory: env.AlertHistory}}
}

// StartPruning serves the retention settings from s and prunes summaries,
// and alert history (T13.4), older than the retention every
// analytics.PruneEvery, from shortly after start until shutdown (#212).
// Call it after UseSummaries.
func (a *App) StartPruning(s store.Store) {
	rs := a.retentionSettings(s)
	a.retention.svc.Store(&retentionService{RetentionSettings: rs, sums: s.Summaries(),
		now: func() time.Time { return time.Now().UTC() }})
	p := &analytics.Pruner{Store: s.Summaries(), History: s.AlertHistory(), Retention: rs.Get, Logger: a.log}
	a.Go(p.Run)
	// The geography breakdown follows the same retention in its own
	// tables; it has no alert history.
	geo := &analytics.Pruner{Store: s.GeoSummaries(), Retention: rs.Get, Logger: a.log}
	a.Go(geo.Run)
}
