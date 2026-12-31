package agents

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// Sync makes the store's environment agents match env in one store
// transaction: configured agents are added or updated, environment agents
// no longer configured are removed with their selections and grants, and
// agents users added are left alone. A user whose selected agent was
// removed has no selection afterwards; nothing picks another agent for
// them. New agents get no grants: administrators see them through the
// role policy and give others access explicitly.
//
// The result and the log line hold IDs only, never a token.
func Sync(ctx context.Context, ag store.Agents, env Env, log *slog.Logger) (store.EnvSyncResult, error) {
	res, err := ag.SyncEnv(ctx, env.Agents)
	if err != nil {
		return store.EnvSyncResult{}, fmt.Errorf("agent registry: %w", err)
	}
	for _, w := range env.Warnings {
		log.Warn(w)
	}
	log.Info("agent registry synced",
		"source", env.Source,
		"configured", len(env.Agents),
		"added", res.Added,
		"updated", res.Updated,
		"removed", res.Removed,
		"cleared_selections", res.ClearedSelections)
	return res, nil
}
