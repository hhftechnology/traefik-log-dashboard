package sqlite_test

import (
	"context"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/sqlite"
)

// before returns the release's migrations up to, not including, the one
// whose name ends in suffix.
func before(t *testing.T, suffix string) fs.FS {
	t.Helper()
	names, err := fs.Glob(sqlite.Migrations, "migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	out := fstest.MapFS{}
	for _, n := range names {
		if strings.HasSuffix(n, suffix) {
			return out
		}
		data, err := fs.ReadFile(sqlite.Migrations, n)
		if err != nil {
			t.Fatal(err)
		}
		out[n] = &fstest.MapFile{Data: data}
	}
	t.Fatalf("no migration ends in %s", suffix)
	return nil
}

// TestDestinationTypesMigration: the migration that adds the Slack and
// Apprise types replaces the type column in place. Every destination keeps
// its type, the rules that point at it and its delivery history, and the
// database still refuses a type it doesn't know.
func TestDestinationTypesMigration(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	var destID, ruleID string
	t.Run("before", func(t *testing.T) {
		sqlite.SetMigrationSource(t, before(t, "_destination_types.sql"))
		s, err := sqlite.Open(ctx, sqlite.Options{Dir: dir, InstallID: installID})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Close() }()
		d, err := s.Destinations().Create(ctx, store.DestinationInput{Name: "tg", Type: store.DestinationTelegram, URL: "v4s1.sealed",
			Enabled: true, ChatID: "-100123", SecretKeyID: "k1-aaaa", Target: "https://api.telegram.org/bot****"})
		if err != nil {
			t.Fatal(err)
		}
		r, err := s.AlertRules().Create(ctx, store.RuleInput{Name: "errors", Enabled: true, TriggerType: store.TriggerInterval,
			Interval: "5m", DestinationIDs: []string{d.ID}, Parameters: []store.RuleParameter{{Parameter: "requests", Enabled: true}}})
		if err != nil {
			t.Fatal(err)
		}
		destID, ruleID = d.ID, r.ID
	})
	db := raw(t, dir)
	if _, err := db.ExecContext(ctx, `INSERT INTO alert_delivery_history (id, rule_id, destination_id, status, payload, created_at)
		VALUES ('h1', ?, ?, 'success', '{}', '2026-12-24T00:00:00.000000Z')`, ruleID, destID); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	s, err := sqlite.Open(ctx, sqlite.Options{Dir: dir, InstallID: installID})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	d, err := s.Destinations().Get(ctx, destID)
	if err != nil || d.Type != store.DestinationTelegram || d.ChatID != "-100123" || d.SecretKeyID != "k1-aaaa" || d.URL != "v4s1.sealed" {
		t.Fatalf("destination after the migration = %+v %v", d, err)
	}
	r, err := s.AlertRules().Get(ctx, ruleID)
	if err != nil || len(r.DestinationIDs) != 1 || r.DestinationIDs[0] != destID {
		t.Fatalf("rule after the migration = %+v %v", r, err)
	}
	for _, typ := range []string{store.DestinationSlack, store.DestinationApprise} {
		if _, err := s.Destinations().Create(ctx, store.DestinationInput{Name: typ, Type: typ, URL: "v4s1.sealed", Enabled: true}); err != nil {
			t.Fatalf("create %s: %v", typ, err)
		}
	}
	db = raw(t, dir)
	var kept string
	if err := db.QueryRowContext(ctx, `SELECT destination_id FROM alert_delivery_history WHERE id = 'h1'`).Scan(&kept); err != nil || kept != destID {
		t.Fatalf("history destination = %q %v", kept, err)
	}
	rows, err := db.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatal(err)
	}
	if rows.Next() {
		t.Fatal("foreign key check found a broken reference")
	}
	_ = rows.Close()
	if _, err := db.ExecContext(ctx, `INSERT INTO alert_destinations (id, name, type, url, enabled, created_at, updated_at)
		VALUES ('dst_bad', 'x', 'pager', 'u', 1, '2026-12-24T00:00:00.000000Z', '2026-12-24T00:00:00.000000Z')`); err == nil {
		t.Fatal("the database took an unknown destination type")
	}
}
