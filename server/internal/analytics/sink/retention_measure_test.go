package sink_test

import (
	"context"
	"database/sql"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/analytics"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/analytics/sink"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/ingest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/postgres"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/postgres/pgtest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/sqlite"
)

// measured is a store opened for a measurement, with a way to read a
// table's size on disk.
type measured struct {
	s          store.Store
	tableBytes func(table string) int64
}

func openMeasured(t *testing.T, engine string) measured {
	t.Helper()
	dir := t.TempDir()
	switch engine {
	case "sqlite":
		st, err := sqlite.Open(context.Background(), sqlite.Options{Dir: dir, InstallID: installID})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		return measured{s: st, tableBytes: func(table string) int64 {
			db, err := sql.Open("sqlite", filepath.Join(dir, sqlite.FileName))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = db.Close() }()
			var n sql.NullInt64
			if err := db.QueryRow(`SELECT SUM(pgsize) FROM dbstat WHERE name = ?`, table).Scan(&n); err != nil {
				t.Fatal(err)
			}
			return n.Int64
		}}
	default:
		schema := pgtest.Schema(t)
		st, err := postgres.Open(context.Background(), postgres.Options{URL: pgtest.DSN(t), Schema: schema, Dir: dir,
			InstallID: installID, MaxConns: 8, StartupTimeout: 30 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		conn := pgtest.Conn(t)
		return measured{s: st, tableBytes: func(table string) int64 {
			// Live size: every batch rewrites its rows, and autovacuum
			// reuses the dead space in steady state.
			if _, err := conn.Exec(context.Background(), `VACUUM FULL `+schema+"."+table); err != nil {
				t.Fatal(err)
			}
			var n int64
			if err := conn.QueryRow(context.Background(), `SELECT pg_total_relation_size($1)`, schema+"."+table).Scan(&n); err != nil {
				t.Fatal(err)
			}
			return n
		}}
	}
}

func envInt(name string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(name)); err == nil && v > 0 {
		return v
	}
	return def
}

// TestMeasureRetentionGrowth records, at 100 and 1,000 requests per second
// spread over two agents (the homelab profile is the first), how many
// bytes a day of each level takes on both engines, and what the default
// retention holds in steady state. Time is accelerated: TLD_MEASURE_MINUTES
// minutes (default 20) of traffic are committed in 1,000-record batches and
// the per-day sizes extrapolated from them. Set TLD_MEASURE_RETENTION=1.
func TestMeasureRetentionGrowth(t *testing.T) {
	if os.Getenv("TLD_MEASURE_RETENTION") == "" {
		t.Skip("set TLD_MEASURE_RETENTION=1 to measure")
	}
	minutes := envInt("TLD_MEASURE_MINUTES", 20)
	start := time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC)
	agents := []string{"a1", "a2"}
	t.Log("| engine | rps | minutes | minute B/row | minute MB/day | hour MB/day | day MB/day | defaults steady state MB |")
	for _, rps := range []int{100, 1_000} {
		for _, engine := range []string{"sqlite", "postgres"} {
			m := openMeasured(t, engine)
			h := newHarness(m.s)
			r := rand.New(rand.NewPCG(uint64(rps), 2))
			for i := range minutes {
				at := start.Add(time.Duration(i) * time.Minute)
				h.clock.Set(at.Add(time.Minute))
				for _, a := range agents {
					recs := syntheticMinute(rps/len(agents), at, r)
					for j := 0; j < len(recs); j += 1000 {
						if err := h.commit(t, a, recs[j:min(j+1000, len(recs))]); err != nil {
							t.Fatal(err)
						}
					}
				}
			}
			minuteRows := float64(minutes * len(agents))
			perMinuteRow := float64(m.tableBytes("summary_minute")) / minuteRows
			// One hour row and one day row per agent so far; each keeps
			// its size once its top lists reach their caps.
			hourRow := float64(m.tableBytes("summary_hour")) / float64(len(agents))
			dayRow := float64(m.tableBytes("summary_day")) / float64(len(agents))
			n := float64(len(agents))
			minuteDay, hourDay, dayDay := perMinuteRow*1440*n, hourRow*24*n, dayRow*n
			d := analytics.DefaultRetention
			steady := minuteDay*d.Minute.Hours()/24 + hourDay*d.Hour.Hours()/24 + dayDay*d.Day.Hours()/24
			t.Logf("| %s | %d | %d | %.0f | %.1f | %.2f | %.3f | %.0f |", engine, rps, minutes, perMinuteRow,
				minuteDay/1e6, hourDay/1e6, dayDay/1e6, steady/1e6)
		}
	}
}

// timedSummaries records how long each prune batch took.
type timedSummaries struct {
	store.Summaries
	mu    sync.Mutex
	took  []time.Duration
	sizes []int
}

func (s *timedSummaries) PruneBatch(ctx context.Context, target store.PruneTarget, agentID string, before time.Time, limit int) (int, error) {
	began := time.Now()
	n, err := s.Summaries.PruneBatch(ctx, target, agentID, before, limit)
	if n > 0 {
		s.mu.Lock()
		s.took, s.sizes = append(s.took, time.Since(began)), append(s.sizes, n)
		s.mu.Unlock()
	}
	return n, err
}

func pct(d []time.Duration, p float64) time.Duration {
	if len(d) == 0 {
		return 0
	}
	s := slices.Clone(d)
	slices.Sort(s)
	return s[min(len(s)-1, int(p*float64(len(s))))]
}

// TestMeasurePruneIngestLatency records how long ingest batches of 1,000
// records take on both engines while TLD_MEASURE_BACKLOG (default 6,000)
// old minute rows of realistic size (about 30 KB each) are pruned, for
// prune batches of 500, 1,000 and 5,000 rows, against a baseline with no
// pruning. Set TLD_MEASURE_RETENTION=1.
func TestMeasurePruneIngestLatency(t *testing.T) {
	if os.Getenv("TLD_MEASURE_RETENTION") == "" {
		t.Skip("set TLD_MEASURE_RETENTION=1 to measure")
	}
	backlog := envInt("TLD_MEASURE_BACKLOG", 6_000)
	old := time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC)
	now := time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC)
	var recs []ingest.Record
	for i, r := range syntheticMinute(500, now, rand.New(rand.NewPCG(9, 9))) {
		recs = append(recs, ingest.Record{Offset: int64(i + 1), Record: r})
	}
	payload, err := sink.Summarize(recs, now)[now].Encode()
	if err != nil {
		t.Fatal(err)
	}
	live := syntheticMinute(1_000, now, rand.New(rand.NewPCG(7, 7)))
	t.Logf("backlog %d minute rows of %d B", backlog, len(payload))
	t.Log("| engine | prune batch rows | ingest p50 | ingest p99 | ingest max | baseline max | prune batch p50 | prune batch max | rows/s |")
	for _, engine := range []string{"sqlite", "postgres"} {
		for _, batch := range []int{500, 1_000, 5_000} {
			m := openMeasured(t, engine)
			ctx := context.Background()
			fixed := func([]byte) ([]byte, int64, error) { return payload, 30_000, nil }
			for i := 0; i < backlog; i += 500 {
				err := m.s.Ingest().Commit(ctx, store.IngestBatch{AgentID: "b1"}, func(ctx context.Context, tx store.Tx) error {
					for j := i; j < min(i+500, backlog); j++ {
						at := old.Add(time.Duration(j) * time.Minute)
						if err := m.s.Summaries().MergeTx(ctx, tx, store.LevelMinute, "b1", at, fixed); err != nil {
							return err
						}
						if j%60 == 0 {
							if err := m.s.Summaries().MergeTx(ctx, tx, store.LevelHour, "b1", analytics.Floor(at, time.Hour), fixed); err != nil {
								return err
							}
						}
					}
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			h := newHarness(m.s)
			h.clock.Set(now.Add(time.Minute))
			ingest := func(n int) []time.Duration {
				var out []time.Duration
				for i := range n {
					j := (i * 1000) % len(live)
					began := time.Now()
					if err := h.commit(t, "live", live[j:j+1000]); err != nil {
						t.Fatal(err)
					}
					out = append(out, time.Since(began))
				}
				return out
			}
			baseline := ingest(20)
			ts := &timedSummaries{Summaries: m.s.Summaries()}
			p := &analytics.Pruner{Store: ts, Now: h.clock.Now, BatchRows: batch,
				Retention: func(context.Context) (analytics.Retention, error) { return analytics.DefaultRetention, nil }}
			done := make(chan error, 1)
			began := time.Now()
			go func() { _, err := p.Cycle(ctx); done <- err }()
			var during []time.Duration
			for running := true; running; {
				select {
				case err := <-done:
					if err != nil {
						t.Fatal(err)
					}
					running = false
				default:
					during = append(during, ingest(1)...)
				}
			}
			elapsed := time.Since(began)
			if left, _, _ := m.s.Summaries().Oldest(ctx, store.LevelMinute, "b1"); !left.IsZero() {
				t.Fatalf("backlog not pruned: oldest %s", left)
			}
			t.Logf("| %s | %d | %s | %s | %s | %s | %s | %s | %.0f |", engine, batch, pct(during, 0.5), pct(during, 0.99),
				pct(during, 1), pct(baseline, 1), pct(ts.took, 0.5), pct(ts.took, 1), float64(backlog)/elapsed.Seconds())
		}
	}
}
