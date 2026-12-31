package app

import (
	"context"
	"sync/atomic"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/archive"
	archivesink "github.com/hhftechnology/traefik-log-dashboard/server/internal/archive/sink"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/ingest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// archiveSlot holds the raw archive, built once the store has opened.
// Until then the archive operations answer 503.
type archiveSlot struct {
	svc atomic.Pointer[archive.Service]
}

func (s *archiveSlot) get() *archive.Service { return s.svc.Load() }

// StartArchive serves the opt-in raw archive from s, with the values the
// environment fixes, cleans it from now until shutdown, and returns the
// ingest sink that archives each batch; pass it to StartIngest after the
// summary sink. On SQLite, stateDir is the volume whose free space the
// archive keeps a reserve on. The archive is off unless an administrator
// or the environment turns it on; its state shows in readiness as an
// optional check, so a full or failing archive never makes the dashboard
// unready.
func (a *App) StartArchive(ctx context.Context, s store.Store, stateDir string) (ingest.Sink, error) {
	env := a.cfg.Archive()
	svc := &archive.Service{
		Store:    s.Archive(),
		Settings: &archive.SettingsStore{Store: s.Settings(), Fixed: archive.Fixed{Enabled: env.Enabled, MaxAge: env.MaxAge, MaxBytes: env.MaxBytes}},
		Logger:   a.log,
	}
	if s.Engine() == "sqlite" && stateDir != "" {
		svc.Disk = archive.VolumeSpace(stateDir)
	}
	if err := svc.Start(ctx); err != nil {
		return nil, err
	}
	a.archive.svc.Store(svc)
	a.readiness.Register("archive", false, func(context.Context) error { return svc.Pressure() })
	c := &archive.Cleaner{Svc: svc}
	a.Go(c.Run)
	if set := svc.Current(); set.Enabled {
		a.log.Info("raw archive is on", "max_age", set.MaxAge.String(), "max_bytes", set.MaxBytes,
			"client_address", set.ClientAddress, "query_strings", set.QueryString)
	}
	return &archivesink.Sink{Svc: svc}, nil
}
