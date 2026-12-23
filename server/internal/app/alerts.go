package app

import (
	"sync/atomic"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/alerts"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/analytics"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/delivery"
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
// and the delivery worker until shutdown, whether or not anyone has the
// dashboard open (#122). Every process runs both; the lease in s lets one
// of them evaluate, and outbox claims give each notification to one
// worker. The scheduler enqueues notifications in the transaction that
// commits each event; the worker sends them through the senders of
// a.alertSenders, which the channel packet (T13.3) fills. Until then
// notifications wait in the outbox and expire after a day. Call it after
// UseSummaries.
func (a *App) StartAlerts(s store.Store) {
	sched := &alerts.Scheduler{
		Store: s,
		Summaries: &analytics.Service{Summaries: s.Summaries(), Gaps: s.Ingest().Gaps,
			Retention: a.retentionSettings(s).Get},
		Dispatcher: delivery.Outbox{},
		Logger:     a.log,
	}
	a.alerts.svc.Store(&httpapi.AlertsService{Store: s, Scheduler: sched})
	a.Go(sched.Run)
	if len(a.alertSenders) == 0 {
		a.log.Info("alert notifications wait in the outbox: no delivery channel is available yet")
	}
	worker := &delivery.Worker{Store: s, Senders: a.alertSenders, Logger: a.log}
	a.Go(worker.Run)
}
