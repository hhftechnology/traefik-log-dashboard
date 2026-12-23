package sink

import (
	"context"
	"log/slog"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/ingest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// HeartbeatEvery is how often coverage is recorded for agents whose
// ingestion is connected but has nothing to commit.
const HeartbeatEvery = 30 * time.Second

// Heartbeat records coverage for every agent whose ingest pipeline is
// connected, so a quiet minute reads as zero requests while one with no
// running ingestion reads as missing.
type Heartbeat struct {
	Store store.Summaries
	// Pipelines returns the running pipelines' counters; a paused one
	// (store or agent unreachable) gets no coverage.
	Pipelines func() []ingest.Stats
	Logger    *slog.Logger
	Now       func() time.Time
}

// Run records coverage every HeartbeatEvery until ctx ends.
func (h Heartbeat) Run(ctx context.Context) {
	t := time.NewTicker(HeartbeatEvery)
	defer t.Stop()
	for {
		h.Beat(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Beat records coverage once.
func (h Heartbeat) Beat(ctx context.Context) {
	now := time.Now
	if h.Now != nil {
		now = h.Now
	}
	for _, st := range h.Pipelines() {
		if st.Paused {
			continue
		}
		if err := h.Store.Cover(ctx, st.AgentID, now().UTC(), CoverageJoin); err != nil && ctx.Err() == nil && h.Logger != nil {
			h.Logger.Warn("summary coverage not recorded", "agent_id", st.AgentID, "err", err.Error())
		}
	}
}
