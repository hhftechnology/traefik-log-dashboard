package archive_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/analytics"
	summarysink "github.com/hhftechnology/traefik-log-dashboard/server/internal/analytics/sink"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/archive"
	archivesink "github.com/hhftechnology/traefik-log-dashboard/server/internal/archive/sink"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/ingest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/postgres"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/postgres/pgtest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/sqlite"
)

const installID = "0123456789abcdef0123456789abcdef"

// eachEngine runs fn on a new SQLite store and a new PostgreSQL store.
// dump returns everything the store holds as text: the SQLite files, or
// every row of every table in the PostgreSQL schema.
func eachEngine(t *testing.T, fn func(t *testing.T, s store.Store, dump func(t *testing.T) string)) {
	t.Run("sqlite", func(t *testing.T) {
		dir := t.TempDir()
		s, err := sqlite.Open(context.Background(), sqlite.Options{Dir: dir, InstallID: installID})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		fn(t, s, func(t *testing.T) string {
			var b strings.Builder
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range entries {
				data, err := os.ReadFile(filepath.Join(dir, e.Name()))
				if err == nil {
					b.Write(data)
				}
			}
			return b.String()
		})
	})
	t.Run("postgres", func(t *testing.T) {
		dsn, schema := pgtest.DSN(t), pgtest.Schema(t)
		s, err := postgres.Open(context.Background(), postgres.Options{
			URL: dsn, Schema: schema, Dir: t.TempDir(), InstallID: installID,
			MaxConns: 8, StartupTimeout: 30 * time.Second,
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		fn(t, s, func(t *testing.T) string {
			ctx := context.Background()
			conn, err := pgx.Connect(ctx, dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.Close(ctx) }()
			rows, err := conn.Query(ctx, `SELECT table_name FROM information_schema.tables WHERE table_schema = $1`, schema)
			if err != nil {
				t.Fatal(err)
			}
			tables, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if err != nil {
				t.Fatal(err)
			}
			var b strings.Builder
			for _, table := range tables {
				name := pgx.Identifier{schema, table}.Sanitize()
				rows, err := conn.Query(ctx, `SELECT t::text FROM `+name+` t`)
				if err != nil {
					t.Fatal(err)
				}
				texts, err := pgx.CollectRows(rows, pgx.RowTo[string])
				if err != nil {
					t.Fatal(err)
				}
				for _, x := range texts {
					b.WriteString(table + ": " + x + "\n")
				}
			}
			return b.String()
		})
	})
}

// t0 is the test clock's start.
var t0 = time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

// harness ingests batches the way the pipeline does: the summaries, then
// the archive, and the batch's progress, in one transaction.
type harness struct {
	s     store.Store
	svc   *archive.Service
	sinks []ingest.Sink
	clock *clock
	off   map[string]int64
}

func newHarness(t *testing.T, s store.Store) *harness {
	t.Helper()
	c := &clock{t: t0}
	svc := &archive.Service{Store: s.Archive(), Settings: &archive.SettingsStore{Store: s.Settings()}, Now: c.Now}
	if err := svc.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	return &harness{s: s, svc: svc, clock: c, off: map[string]int64{},
		sinks: []ingest.Sink{&summarysink.Sink{Store: s.Summaries(), Now: c.Now}, &archivesink.Sink{Svc: svc}}}
}

// on turns the archive on with the defaults changed by change.
func (h *harness) on(change func(*archive.Settings)) {
	set := archive.Defaults
	set.Enabled = true
	if change != nil {
		change(&set)
	}
	h.svc.SetForTest(set)
}

// rec is one agent record at at, with fields that must never be stored.
func rec(at time.Time, i int) json.RawMessage {
	b, _ := json.Marshal(map[string]any{
		"format": "json", "timestamp": at.UTC().Format("2006-01-02T15:04:05.000Z"),
		"clientHost": "198.51.100.77", "clientAddr": "198.51.100.77:51234", "clientUsername": "alice-basic-auth",
		"requestMethod": "GET", "requestHost": "app.example.test",
		"requestPath": fmt.Sprintf("/orders/%d?token=s3cr3t-token&page=2", i%50), "requestProtocol": "HTTP/2.0",
		"downstreamStatus": 200 + (i%4)*100, "durationMs": int64(i % 300), "originDurationMs": int64(i % 250),
		"downstreamContentBytes": 1000 + i, "requestContentBytes": 10, "entryPointName": "websecure",
		"routerName": "orders@docker", "serviceName": fmt.Sprintf("svc-%d@docker", i%5),
		"serviceUrl": "http://10.0.0.9:8080", "serviceAddr": "10.0.0.9:8080",
		"headers": map[string]any{"request": map[string]string{
			"Authorization": "Bearer header-secret", "Cookie": "sid=cookie-secret", "User-Agent": "Mozilla/5.0 (X11; ua-secret-detail) Firefox/140.0",
		}},
	})
	return b
}

// commit ingests recs for agent in one batch.
func (h *harness) commit(t *testing.T, agent string, recs []json.RawMessage) {
	t.Helper()
	if err := h.try(agent, recs); err != nil {
		t.Fatal(err)
	}
}

func (h *harness) try(agent string, recs []json.RawMessage) error {
	b := &ingest.Batch{AgentID: agent}
	off := h.off[agent]
	for _, r := range recs {
		off += 100
		b.Records = append(b.Records, ingest.Record{Offset: off, Record: r})
	}
	sb := store.IngestBatch{AgentID: agent,
		Progress: []store.IngestProgress{{Source: "access", Generation: 1, Offset: off, Seq: off / 100}}}
	err := h.s.Ingest().Commit(context.Background(), sb, func(ctx context.Context, tx store.Tx) error {
		for _, s := range h.sinks {
			if err := s.Apply(ctx, tx, b); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		h.off[agent] = off
	}
	return err
}

// records builds n records one second apart, the newest at end.
func records(end time.Time, n, from int) []json.RawMessage {
	out := make([]json.RawMessage, n)
	for i := range n {
		out[i] = rec(end.Add(-time.Duration(n-1-i)*time.Second), from+i)
	}
	return out
}

// summaryRequests is every request the minute summaries of agent count.
func summaryRequests(t *testing.T, s store.Store, agent string) int64 {
	t.Helper()
	rows, err := s.Summaries().Range(context.Background(), store.LevelMinute, []string{agent},
		t0.Add(-30*24*time.Hour), t0.Add(30*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	var n int64
	for _, r := range rows {
		sum, err := analytics.Decode(r.Payload)
		if err != nil {
			t.Fatal(err)
		}
		n += sum.Requests
	}
	return n
}

// all returns every archived record of agent, newest first.
func all(t *testing.T, s store.Store, agent string) []store.ArchiveRecord {
	t.Helper()
	recs, err := s.Archive().Search(context.Background(), store.ArchiveQuery{AgentID: agent,
		From: time.UnixMilli(0), To: t0.Add(365 * 24 * time.Hour), Limit: 1_000_000})
	if err != nil {
		t.Fatal(err)
	}
	return recs
}

// usage returns the store's counts and checks them against the rows.
func usage(t *testing.T, s store.Store, agents ...string) store.ArchiveUsage {
	t.Helper()
	u, err := s.Archive().Usage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var n, b int64
	for _, a := range agents {
		for _, r := range all(t, s, a) {
			n++
			b += r.Bytes
		}
	}
	if u.Records != n || u.Bytes != b {
		t.Fatalf("usage %d records %d bytes, rows hold %d and %d", u.Records, u.Bytes, n, b)
	}
	return u
}
