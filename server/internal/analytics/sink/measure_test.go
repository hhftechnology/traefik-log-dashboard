package sink_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/postgres"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/postgres/pgtest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/sqlite"
)

// syntheticMinute returns rps*60 records of one minute with bounded but
// realistic variety: 25 services, 40 routers, 8 hosts, 3 entry points,
// paths drawn from 20,000 with a long tail, 14 client families.
func syntheticMinute(rps int, start time.Time, r *rand.Rand) []json.RawMessage {
	uas := []string{"Mozilla/5.0 Chrome/131.0 Safari/537.36", "Mozilla/5.0 Firefox/133.0", "curl/8.11", "Go-http-client/2.0",
		"Mozilla/5.0 Safari/604.1", "Mozilla/5.0 Chrome/131.0 Edg/131.0", "kube-probe/1.31", "python-requests/2.32",
		"Mozilla/5.0 (compatible; Googlebot/2.1)", "Wget/1.24", "okhttp/4.12", "Mozilla/5.0 OPR/86.0", "Prometheus/3.0", "UptimeRobot/2.0"}
	statuses := []int{200, 200, 200, 200, 200, 200, 204, 301, 302, 304, 400, 401, 403, 404, 404, 429, 500, 502, 503}
	zipf := rand.NewZipf(r, 1.1, 1, 19_999)
	out := make([]json.RawMessage, 0, rps*60)
	for i := range rps * 60 {
		at := start.Add(time.Duration(i) * time.Minute / time.Duration(rps*60))
		svc := r.IntN(25)
		b, _ := json.Marshal(map[string]any{
			"format": "json", "timestamp": at.Format("2006-01-02T15:04:05.000Z"),
			"requestHost": fmt.Sprintf("host-%d.example.test", r.IntN(8)), "requestPath": fmt.Sprintf("/api/v1/item/%d?q=%d", zipf.Uint64(), i),
			"downstreamStatus": statuses[r.IntN(len(statuses))], "durationMs": int64(math.Exp(r.NormFloat64()*1.1 + math.Log(40))),
			"originDurationMs": int64(math.Exp(r.NormFloat64()*1.1 + math.Log(35))), "downstreamContentBytes": r.IntN(50_000),
			"requestContentBytes": r.IntN(2_000), "entryPointName": []string{"web", "websecure", "metrics"}[r.IntN(3)],
			"routerName": fmt.Sprintf("router-%d@docker", r.IntN(40)), "serviceName": fmt.Sprintf("service-%d@docker", svc),
			"clientHost": "192.0.2.1", "headers": map[string]any{"request": map[string]string{"User-Agent": uas[r.IntN(len(uas))]}},
		})
		out = append(out, b)
	}
	return out
}

// TestMeasureBucketBytes records the size of one minute's summary rows at
// 100, 1,000 and 10,000 requests per second on both engines, and the
// commit time of 1,000-record batches. Set TLD_MEASURE_SUMMARIES=1 to run.
func TestMeasureBucketBytes(t *testing.T) {
	if os.Getenv("TLD_MEASURE_SUMMARIES") == "" {
		t.Skip("set TLD_MEASURE_SUMMARIES=1 to measure")
	}
	start := time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC)
	for _, rps := range []int{100, 1_000, 10_000} {
		recs := syntheticMinute(rps, start, rand.New(rand.NewPCG(uint64(rps), 1)))
		for _, engine := range []string{"sqlite", "postgres"} {
			var s store.Store
			var tableBytes func(table string) int64
			dir := t.TempDir()
			switch engine {
			case "sqlite":
				st, err := sqlite.Open(context.Background(), sqlite.Options{Dir: dir, InstallID: installID})
				if err != nil {
					t.Fatal(err)
				}
				s = st
				tableBytes = func(table string) int64 {
					db, err := sql.Open("sqlite", filepath.Join(dir, sqlite.FileName))
					if err != nil {
						t.Fatal(err)
					}
					defer func() { _ = db.Close() }()
					var n int64
					if err := db.QueryRow(`SELECT SUM(pgsize) FROM dbstat WHERE name = ?`, table).Scan(&n); err != nil {
						t.Fatal(err)
					}
					return n
				}
			case "postgres":
				schema := pgtest.Schema(t)
				st, err := postgres.Open(context.Background(), postgres.Options{URL: pgtest.DSN(t), Schema: schema, Dir: dir,
					InstallID: installID, MaxConns: 8, StartupTimeout: 30 * time.Second})
				if err != nil {
					t.Fatal(err)
				}
				s = st
				conn := pgtest.Conn(t)
				tableBytes = func(table string) int64 {
					var n int64
					if err := conn.QueryRow(context.Background(), `SELECT pg_total_relation_size($1)`, schema+"."+table).Scan(&n); err != nil {
						t.Fatal(err)
					}
					return n
				}
			}
			h := newHarness(s)
			h.clock.Set(start.Add(time.Minute))
			var worst, total time.Duration
			batches := 0
			for i := 0; i < len(recs); i += 1000 {
				began := time.Now()
				if err := h.commit(t, "a1", recs[i:min(i+1000, len(recs))]); err != nil {
					t.Fatal(err)
				}
				took := time.Since(began)
				worst, total, batches = max(worst, took), total+took, batches+1
			}
			rows := map[store.SummaryLevel]int{}
			for _, level := range store.Levels {
				for _, r := range h.rows(t, level, "a1") {
					rows[level] += len(r.Payload)
				}
			}
			sum := levelTotals(t, h, store.LevelMinute, "a1")
			t.Logf("| %s | %d | %d | %d B | %d B | %d B | %d / %d B | %d | %.1f ms | %.1f ms |", engine, rps, len(recs),
				rows[store.LevelMinute], rows[store.LevelHour], rows[store.LevelDay],
				tableBytes("summary_minute"), tableBytes("summary_day"), len(sum.Paths.Items),
				float64(total.Microseconds())/float64(batches)/1000, float64(worst.Microseconds())/1000)
			_ = s.Close()
		}
	}
}
