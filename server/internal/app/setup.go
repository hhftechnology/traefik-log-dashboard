package app

import (
	"context"
	"fmt"
	"sync"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/identity"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// errSetupNotReady answers while no setup service is in place, such as
// when the store could not be opened. The API then serves nothing
// protected and answers 503.
var errSetupNotReady = fmt.Errorf("%w: setup state is not ready", store.ErrUnavailable)

// setupSlot is the API's setup service. The handler is built before the
// store opens, so the service is put in later with UseSetup.
type setupSlot struct {
	mu  sync.RWMutex
	svc httpapi.SetupService
}

func (s *setupSlot) get() httpapi.SetupService {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.svc
}

func (s *setupSlot) Required(ctx context.Context) (bool, error) {
	svc := s.get()
	if svc == nil {
		return false, errSetupNotReady
	}
	return svc.Required(ctx)
}

func (s *setupSlot) Complete(ctx context.Context, a identity.Attempt) (store.User, error) {
	svc := s.get()
	if svc == nil {
		return store.User{}, errSetupNotReady
	}
	return svc.Complete(ctx, a)
}

// UseSetup puts the first-administrator setup in place. Until it is
// called, every operation but probes, the version and client settings
// answers 503.
func (a *App) UseSetup(svc httpapi.SetupService) {
	a.setup.mu.Lock()
	defer a.setup.mu.Unlock()
	a.setup.svc = svc
}
