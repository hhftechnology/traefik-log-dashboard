package app

import (
	"context"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/auth"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/identity"
)

// pruneEvery is how often ended sessions are deleted from the store.
const pruneEvery = time.Hour

// accountsSlot holds the account service, which is built once the store
// has opened. Until then sign-in answers 503 and nobody is authenticated.
type accountsSlot struct {
	svc atomic.Pointer[identity.Service]
}

func (s *accountsSlot) get() *identity.Service { return s.svc.Load() }

// Authenticate accepts a live session cookie once the account service is
// in place.
func (s *accountsSlot) Authenticate(r *http.Request) (auth.Principal, error) {
	svc := s.get()
	if svc == nil {
		return auth.Principal{}, auth.ErrUnauthenticated
	}
	return svc.Sessions.Authenticate(r)
}

// UseAccounts puts sign-in, sessions and user administration in place,
// and starts deleting ended sessions every hour.
func (a *App) UseAccounts(svc *identity.Service) {
	if !a.accounts.svc.CompareAndSwap(nil, svc) {
		a.accounts.svc.Store(svc)
		return
	}
	a.Go(func(ctx context.Context) {
		t := time.NewTicker(pruneEvery)
		defer t.Stop()
		for {
			if svc := a.accounts.get(); svc != nil {
				if n, err := svc.Sessions.Prune(ctx); err != nil {
					a.log.Warn("ended sessions could not be deleted", "err", err)
				} else if n > 0 {
					a.log.Debug("ended sessions deleted", "count", n)
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	})
}
