package audit_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/audit"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/auth"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/sqlite"
)

func openStore(t *testing.T, now func() time.Time) store.Store {
	t.Helper()
	s, err := sqlite.Open(context.Background(), sqlite.Options{Dir: t.TempDir(), InstallID: "synthetic-install", Now: now})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// TestAuditAppendOnlyInterface: the repository offers no way to change
// or delete one event, only to append, list and prune by age.
func TestAuditAppendOnlyInterface(t *testing.T) {
	typ := reflect.TypeFor[store.Audit]()
	var names []string
	for i := range typ.NumMethod() {
		names = append(names, typ.Method(i).Name)
	}
	if want := []string{"Append", "List", "PruneOlderThan"}; !slices.Equal(names, want) {
		t.Fatalf("store.Audit methods = %v, want %v", names, want)
	}
}

// TestAuditRecordsOnlyAllowedDetails: each action takes only its own
// typed detail fields and values.
func TestAuditRecordsOnlyAllowedDetails(t *testing.T) {
	ctx := context.Background()
	for _, e := range []audit.Entry{
		{Action: "user.exploded"},
		{Action: audit.Logout, Details: audit.Details{Role: store.RoleAdmin}},
		{Action: audit.UserCreated, Details: audit.Details{Role: "root"}},
		{Action: audit.LoginSucceeded, Details: audit.Details{Method: "magic"}},
		{Action: audit.TokenCreated, Details: audit.Details{Scopes: []string{"synthetic-secret-value"}}},
		{Action: audit.UserDeleted, Outcome: audit.Failure},
	} {
		if _, err := audit.Event(ctx, e); !errors.Is(err, audit.ErrInvalid) || !errors.Is(err, store.ErrInvalid) {
			t.Errorf("Event(%+v) = %v, want ErrInvalid", e, err)
		}
	}
	ev, err := audit.Event(ctx, audit.Entry{Action: audit.UserRoleChanged, TargetID: "usr_1",
		Details: audit.Details{Role: store.RoleAdmin, OldRole: store.RoleViewer}})
	if err != nil || string(ev.Details) != `{"role":"admin","old_role":"viewer"}` || ev.TargetKind != audit.TargetUser {
		t.Fatalf("Event = %+v, %v", ev, err)
	}
	// The actor comes from the signed-in caller, and an API token says so.
	ctx = auth.NewContext(ctx, auth.Principal{ID: "usr_2", TokenID: "tok-1"})
	ctx = audit.WithRequest(ctx, "req-1", "192.0.2.0/24")
	ev, err = audit.Event(ctx, audit.Entry{Action: audit.UserDeleted, TargetID: "usr_1"})
	if err != nil || ev.ActorKind != audit.ActorAPIToken || ev.ActorID != "usr_2" || ev.RequestID != "req-1" ||
		ev.IPPrefix != "192.0.2.0/24" {
		t.Fatalf("Event with a token caller = %+v, %v", ev, err)
	}
	// A bad entry fails the write it was attached to.
	s := openStore(t, nil)
	bad := audit.Attach(context.Background(), audit.Entry{Action: audit.UserCreated, Details: audit.Details{Fields: []string{"x"}}})
	if _, err := s.Users().Create(bad, store.NewUser{Username: "u", Role: store.RoleViewer, PasswordHash: "h"}); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("create with a bad audit entry = %v, want ErrInvalid", err)
	}
	if l, _ := s.Users().List(context.Background(), "", 10); len(l) != 0 {
		t.Fatalf("users after the failed create: %+v", l)
	}
}

// TestFailedLoginAuditRateBounded: a flood of refused sign-ins writes at
// most the burst, then one per interval; the next one written counts
// those left out.
func TestFailedLoginAuditRateBounded(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	s := openStore(t, clock)
	r := audit.NewRecorder(s.Audit(), audit.RecorderOptions{Now: clock, Limit: audit.FailureLimit{Burst: 5, Every: 10 * time.Second}})
	refuse := func() {
		r.Failure(context.Background(), audit.Entry{Action: audit.LoginFailed, Details: audit.Details{Reason: "credentials"}})
	}
	for range 1000 {
		refuse()
	}
	list, err := s.Audit().List(context.Background(), store.AuditQuery{Limit: store.MaxAuditPage})
	if err != nil || len(list) != 5 {
		t.Fatalf("a flood of 1000 refusals wrote %d events (%v), want the burst of 5", len(list), err)
	}
	now = now.Add(10 * time.Second)
	refuse()
	list, _ = s.Audit().List(context.Background(), store.AuditQuery{Limit: 1})
	if len(list) != 1 || string(list[0].Details) != `{"reason":"credentials","suppressed":995}` || list[0].Outcome != audit.Failure {
		t.Fatalf("the next refusal written = %+v, want it to count the 995 left out", list)
	}
	var none *audit.Recorder
	none.Failure(context.Background(), audit.Entry{Action: audit.LoginFailed}) // records nothing
}

// TestAuditRetentionPrune deletes events older than the retention, and
// only those, on a fake clock.
func TestAuditRetentionPrune(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	s := openStore(t, func() time.Time { return now })
	ctx := context.Background()
	for _, age := range []time.Duration{400 * 24 * time.Hour, 366 * 24 * time.Hour, 364 * 24 * time.Hour, time.Hour} {
		if _, err := s.Audit().Append(ctx, store.AuditEvent{At: now.Add(-age), ActorKind: audit.ActorAnonymous,
			Action: string(audit.LoginFailed), Outcome: audit.Failure}); err != nil {
			t.Fatal(err)
		}
	}
	p := &audit.Pruner{Store: s.Audit(), Now: func() time.Time { return now }}
	n, err := p.Prune(ctx)
	if err != nil || n != 2 {
		t.Fatalf("prune = %d, %v; want the 2 events older than 365 days", n, err)
	}
	left, _ := s.Audit().List(ctx, store.AuditQuery{})
	if len(left) != 2 {
		t.Fatalf("%d events left, want 2", len(left))
	}
	p.Retention = 2 * time.Hour
	if n, err := p.Prune(ctx); err != nil || n != 1 {
		t.Fatalf("prune with a 2-hour retention = %d, %v; want 1", n, err)
	}
}
