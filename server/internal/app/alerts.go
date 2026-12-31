package app

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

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

// StartAlerts serves the alert rules and notification destinations from
// s and runs the alert scheduler and the delivery worker until shutdown,
// whether or not anyone has the dashboard open (#122). Every process runs
// both; the lease in s lets one of them evaluate, and outbox claims give
// each notification to one worker. The scheduler enqueues notifications
// in the transaction that commits each event; the worker sends them to
// Discord, Telegram, Slack, Apprise and generic webhooks. key seals
// destination secrets at rest; nil (not loaded) leaves secrets unwritable
// and unreadable, so sends wait and destination changes answer 503. Call
// it after UseSummaries.
func (a *App) StartAlerts(s store.Store, key delivery.Secrets) {
	allowPrivate := a.cfg.AlertAllowPrivateWebhooks()
	channels := &delivery.Channels{
		Guard: &delivery.Guard{AllowPrivate: allowPrivate},
		Key:   key,
		AgentName: func(ctx context.Context, id string) string {
			if ag, err := s.Agents().Get(ctx, id); err == nil {
				return ag.Name
			}
			return ""
		},
	}
	sched := &alerts.Scheduler{
		Store: s,
		Summaries: &analytics.Service{Summaries: s.Summaries(), Gaps: s.Ingest().Gaps,
			Retention: a.retentionSettings(s).Get},
		Dispatcher: delivery.Outbox{},
		Logger:     a.log,
	}
	rs := a.retentionSettings(s)
	a.alerts.svc.Store(&httpapi.AlertsService{Store: s, Scheduler: sched, Channels: channels,
		HistoryRetention: func(ctx context.Context) (time.Duration, error) {
			r, err := rs.Get(ctx)
			return r.History(), err
		}})
	a.Go(sched.Run)
	if allowPrivate {
		a.log.Warn("alert notifications may reach private and local addresses (ALERT_ALLOW_PRIVATE_WEBHOOKS=true)")
		// Shown in the readiness report, so the setting is visible.
		a.readiness.Register("alert_private_webhooks_allowed", false, func(context.Context) error { return nil })
	}
	a.readiness.Register("destination_secrets", false, destinationSecretsCheck(s, key))
	worker := &delivery.Worker{Store: s, Senders: channels.Senders(), Logger: a.log}
	a.Go(worker.Run)
}

// destinationSecretsCheck fails while a stored destination secret can't
// be opened with the loaded key, because notifications to it can't be
// sent. It never makes the server unready.
func destinationSecretsCheck(s store.Store, key delivery.Secrets) httpapi.CheckFunc {
	return func(ctx context.Context) error {
		id := ""
		if key != nil {
			id = key.ID()
		}
		n, err := s.Destinations().SecretsNotUnder(ctx, id)
		switch {
		case err != nil:
			return errors.New(store.PublicMessage(err))
		case n > 0 && key == nil:
			return fmt.Errorf("secret key: missing; %d notification destinations can't be sent to", n)
		case n > 0:
			return fmt.Errorf("secret key: %d notification destinations are under another key", n)
		}
		return nil
	}
}
