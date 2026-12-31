package app

import (
	"context"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/buildinfo"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/releases"
)

// newReleases builds the update checker (T23.2) and starts it. With
// DASHBOARD_UPDATE_CHECKS=off it makes no request; its status says so.
func (a *App) newReleases() *releases.Checker {
	c := releases.NewChecker(releases.Options{
		Disabled:  !a.cfg.UpdateChecks(),
		Installed: buildinfo.Get().Version,
		Agents:    a.agentVersions,
		Logger:    a.log,
	})
	a.Go(c.Run)
	return c
}

// agentVersions lists every registered agent with the version and API
// version its last health check read. Before the store opens it lists
// none; before the first check of an agent its versions are empty.
func (a *App) agentVersions(ctx context.Context) ([]releases.AgentVersion, error) {
	svc := a.agents.get()
	if svc == nil {
		return nil, nil
	}
	list, err := svc.Agents.List(ctx)
	if err != nil {
		return nil, err
	}
	checker := a.health.c.Load()
	out := make([]releases.AgentVersion, 0, len(list))
	for _, ag := range list {
		v := releases.AgentVersion{ID: ag.ID, Name: ag.Name}
		if checker != nil {
			if res, ok := checker.Get(ag.ID); ok {
				v.Version, v.APIVersion = res.Version, res.APIVersion
			}
		}
		out = append(out, v)
	}
	return out, nil
}
