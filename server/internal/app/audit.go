package app

import (
	"sync/atomic"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/audit"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// auditSlot holds the audit log once the store has opened. Until then
// reading it answers 503.
type auditSlot struct {
	log atomic.Value // store.Audit
}

func (s *auditSlot) get() store.Audit {
	if l, ok := s.log.Load().(store.Audit); ok {
		return l
	}
	return nil
}

// StartAuditLog serves the audit log of s to administrators and deletes
// events older than DASHBOARD_AUDIT_RETENTION every hour, in bounded
// batches, until shutdown.
func (a *App) StartAuditLog(s store.Store) {
	a.audit.log.Store(s.Audit())
	p := &audit.Pruner{Store: s.Audit(), Retention: a.cfg.AuditRetention(), Logger: a.log}
	a.Go(p.Run)
}
