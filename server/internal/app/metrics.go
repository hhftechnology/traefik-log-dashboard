package app

import (
	"context"
	"slices"
	"sync/atomic"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/analytics"
	summarysink "github.com/hhftechnology/traefik-log-dashboard/server/internal/analytics/sink"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/ingest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// metricsSlot holds the summary reader, built once the store has opened.
// Until then the metrics operations answer 503.
type metricsSlot struct {
	src atomic.Pointer[metricsSource]
}

// source returns the reader, or nil (never a nil pointer in an
// interface) before UseSummaries.
func (m *metricsSlot) source() httpapi.MetricsSource {
	if s := m.src.Load(); s != nil {
		return s
	}
	return nil
}

// metricsSource reads summaries and knows the agents a combined read may
// cover: the registered ones and the one ingested from the environment.
type metricsSource struct {
	svc     *analytics.Service
	geo     *analytics.GeoService
	agents  store.Agents
	ingests func() []string
}

func (m *metricsSource) Run(ctx context.Context, q analytics.Query) (analytics.Result, error) {
	return m.svc.Run(ctx, q)
}

// RunGeo reads the geography breakdown (T27.5).
func (m *metricsSource) RunGeo(ctx context.Context, q analytics.GeoQuery) (analytics.GeoResult, error) {
	return m.geo.Run(ctx, q)
}

func (m *metricsSource) Agents(ctx context.Context) ([]store.Agent, error) {
	list, err := m.agents.List(ctx)
	if err != nil {
		return nil, err
	}
	for _, id := range m.ingests() {
		if !slices.ContainsFunc(list, func(a store.Agent) bool { return a.ID == id }) {
			list = append(list, store.Agent{ID: id})
		}
	}
	return list, nil
}

// SummarySink returns the ingest sink that writes summaries into s, with
// each request's country from the local GeoIP file (never an address).
// Pass it to StartIngest.
func (a *App) SummarySink(s store.Store) ingest.Sink {
	sk := &summarysink.Sink{Store: s.Summaries(), Locate: a.geo}
	if ui := a.cfg.UI(); ui.GeoBreakdown {
		// The geography breakdown (T27.4): places by service and router,
		// with regions and cities while the setting is on and the loaded
		// file can name them.
		sk.Geo = s.GeoSummaries()
		cities := ui.GeoCities
		sk.GeoCities = func() bool { return cities && a.geo.CitiesAvailable() }
	}
	return sk
}

// UseSummaries serves the overview and the traffic and client metrics
// from the summaries in s, and records ingestion coverage every
// summarysink.HeartbeatEvery while pipelines run. Call it after
// StartIngest.
func (a *App) UseSummaries(s store.Store) {
	running := func() []ingest.Stats {
		if a.ingest == nil {
			return nil
		}
		return a.ingest.Stats()
	}
	ingests := func() []string {
		if a.ingest == nil {
			return nil
		}
		return a.ingest.Running()
	}
	a.metrics.src.Store(&metricsSource{
		svc: &analytics.Service{Summaries: s.Summaries(), Gaps: s.Ingest().Gaps,
			Retention: a.retentionSettings(s).Get},
		geo: &analytics.GeoService{Summaries: s.GeoSummaries(), Gaps: s.Ingest().Gaps,
			Retention: a.retentionSettings(s).Get},
		agents:  s.Agents(),
		ingests: ingests,
	})
	hb := summarysink.Heartbeat{Store: s.Summaries(), Pipelines: running, Logger: a.log}
	a.Go(hb.Run)
	if a.cfg.UI().GeoBreakdown {
		geoHB := summarysink.Heartbeat{Store: s.GeoSummaries(), Pipelines: running, Logger: a.log}
		a.Go(geoHB.Run)
	}
}
