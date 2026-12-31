package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/postgres/pgtest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/storetest"
)

// TestStoreUnavailable fails every database call of every operation once.
func TestStoreUnavailable(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, Options{URL: pgtest.DSN(t), Schema: pgtest.Schema(t), Dir: t.TempDir(),
		InstallID: "0123456789abcdef0123456789abcdef", MaxConns: 4, StartupTimeout: 30 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	f := &storetest.Faults{}
	cfg := s.pool.Config()
	cfg.ConnConfig.Tracer = faultTracer{f}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	s.pool.Close()
	s.pool = pool
	storetest.RunUnavailable(t, s, f)
}

// faultTracer makes the statement its Faults picks run with a context that
// is already cancelled, so it fails before it reaches the server.
type faultTracer struct{ f *storetest.Faults }

func (t faultTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	if q.SQL == "rollback" { // changes nothing the store could report
		return ctx
	}
	if err := t.f.Step(); err != nil {
		var cancel context.CancelCauseFunc
		ctx, cancel = context.WithCancelCause(ctx)
		cancel(err)
	}
	return ctx
}

func (faultTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}
