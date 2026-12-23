package app

import (
	"sync/atomic"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/alerts"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/analytics"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// alertsSlot holds the alerts service, built once the store has opened.
// Until then the alert operations answer 503.
type alertsSlot struct {
	svc atomic.Pointer[httpapi.AlertsService]
}

func (a *alertsSlot) get() *httpapi.AlertsService { return a.svc.Load() }

// StartAlerts serves the alert rules from s and runs the alert scheduler
// until shutdown, whether or not anyone has the dashboard open (#122).
// Every process runs one; the lease in s lets one of them evaluate.
// Events are kept in s and nothing is sent until delivery (T13.2) lands.
// Call it after UseSummaries.
func (a *App) StartAlerts(s store.Store) {
	sched := &alerts.Scheduler{
		Store: s,
		Summaries: &analytics.Service{Summaries: s.Summaries(), Gaps: s.Ingest().Gaps,
			Retention: a.retentionSettings(s).Get},
		Logger: a.log,
	}
	a.alerts.svc.Store(&httpapi.AlertsService{Store: s, Scheduler: sched})
	a.Go(sched.Run)
}
