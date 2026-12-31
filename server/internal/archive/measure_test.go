package archive_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	_ "modernc.org/sqlite" // the dbstat reader

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/archive"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/postgres"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/postgres/pgtest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/sqlite"
)

// TestMeasureArchiveBytes measures the disk each archived record takes on
// both engines, with its two indexes, against what the byte budget
// counts. It runs only with TLD_MEASURE_ARCHIVE=1 (evidence for T12.4).
func TestMeasureArchiveBytes(t *testing.T) {
	if os.Getenv("TLD_MEASURE_ARCHIVE") != "1" {
		t.Skip("set TLD_MEASURE_ARCHIVE=1 to measure")
	}
	const n = 50_000
	for _, mode := range []string{archive.ClientNone, archive.ClientTruncated} {
		for _, engine := range []string{"sqlite", "postgres"} {
			t.Run(engine+"/"+mode, func(t *testing.T) {
				dir := t.TempDir()
				var s store.Store
				var size func() int64
				if engine == "sqlite" {
					st, err := sqlite.Open(context.Background(), sqlite.Options{Dir: dir, InstallID: installID})
					if err != nil {
						t.Fatal(err)
					}
					s = st
					size = func() int64 {
						db, err := sql.Open("sqlite", filepath.Join(dir, sqlite.FileName))
						if err != nil {
							t.Fatal(err)
						}
						defer func() { _ = db.Close() }()
						var b sql.NullInt64
						if err := db.QueryRow(`SELECT SUM(pgsize) FROM dbstat WHERE name IN
							('archive_records', 'archive_records_agent_time', 'archive_records_time')`).Scan(&b); err != nil {
							t.Fatal(err)
						}
						return b.Int64
					}
				} else {
					dsn, schema := pgtest.DSN(t), pgtest.Schema(t)
					st, err := postgres.Open(context.Background(), postgres.Options{URL: dsn, Schema: schema, Dir: dir,
						InstallID: installID, MaxConns: 8, StartupTimeout: 30 * time.Second})
					if err != nil {
						t.Fatal(err)
					}
					s = st
					size = func() int64 {
						conn, err := pgx.Connect(context.Background(), dsn)
						if err != nil {
							t.Fatal(err)
						}
						defer func() { _ = conn.Close(context.Background()) }()
						var b int64
						if err := conn.QueryRow(context.Background(), `SELECT pg_total_relation_size($1)`,
							schema+".archive_records").Scan(&b); err != nil {
							t.Fatal(err)
						}
						return b
					}
				}
				t.Cleanup(func() { _ = s.Close() })
				h := newHarness(t, s)
				h.on(func(set *archive.Settings) { set.ClientAddress = mode })
				for b := 0; b < n/1000; b++ {
					recs := make([]json.RawMessage, 1000)
					for i := range recs {
						k := b*1000 + i
						recs[i] = measuredRecord(t0.Add(time.Duration(k)*10*time.Millisecond), k)
					}
					h.commit(t, "edge-01", recs)
				}
				u := usage(t, s, "edge-01")
				disk := size()
				t.Logf("%s, client address %s: %d records, counted %d B (%.0f B/record), on disk %d B (%.0f B/record, %.2fx the count)",
					engine, mode, u.Records, u.Bytes, float64(u.Bytes)/float64(u.Records), disk,
					float64(disk)/float64(u.Records), float64(disk)/float64(u.Bytes))
			})
		}
	}
}

// measuredRecord is a typical request: 25 services, 2,000 paths.
func measuredRecord(at time.Time, i int) json.RawMessage {
	b, _ := json.Marshal(map[string]any{
		"timestamp": at.UTC().Format("2006-01-02T15:04:05.000Z"), "clientHost": fmt.Sprintf("198.51.%d.%d", i%200, i%250),
		"requestMethod": []string{"GET", "POST", "GET", "HEAD"}[i%4], "requestHost": fmt.Sprintf("app%d.example.test", i%8),
		"requestPath": fmt.Sprintf("/api/v2/resources/%d/items/%d", i%2000, i%37), "downstreamStatus": []int{200, 200, 304, 404, 500}[i%5],
		"durationMs": i % 900, "downstreamContentBytes": 512 + i%20000, "entryPointName": "websecure",
		"routerName": fmt.Sprintf("router-%d@docker", i%40), "serviceName": fmt.Sprintf("service-%d@docker", i%25),
	})
	return b
}
