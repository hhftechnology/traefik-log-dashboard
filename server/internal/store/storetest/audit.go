package storetest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// testAuditLog covers Append, List with its filters and cursor, and
// pruning by age in bounded batches.
func testAuditLog(t *testing.T, s store.Store) {
	ctx := context.Background()
	a := s.Audit()
	t0 := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	isErr(t, store.ErrInvalid)(a.Append(ctx, store.AuditEvent{Action: "Bad Action", ActorKind: "user", Outcome: store.AuditSuccess}))
	isErr(t, store.ErrInvalid)(a.Append(ctx, store.AuditEvent{Action: "user.created", ActorKind: "user", Outcome: "maybe"}))
	isErr(t, store.ErrInvalid)(a.Append(ctx, store.AuditEvent{Action: "user.created", ActorKind: "user",
		Outcome: store.AuditSuccess, Details: []byte(`["not", "an", "object"]`)}))

	var all []store.AuditEvent
	for i := range 7 {
		actor := "usr_a"
		if i%2 == 1 {
			actor = "usr_b"
		}
		e := must(a.Append(ctx, store.AuditEvent{
			At: t0.Add(time.Duration(i) * time.Minute), ActorKind: "user", ActorID: actor,
			Action: "user.role_changed", TargetKind: "user", TargetID: fmt.Sprintf("usr_t%d", i),
			Outcome: store.AuditSuccess, RequestID: fmt.Sprintf("req-%d", i), IPPrefix: "192.0.2.0/24",
			Details: []byte(`{"role":"viewer"}`),
		}))(t)
		if e.ID == "" || !e.At.Equal(t0.Add(time.Duration(i)*time.Minute)) {
			t.Fatalf("appended event = %+v", e)
		}
		all = append(all, e)
	}
	// Two events at the same time are both listed, ordered by ID.
	same := must(a.Append(ctx, store.AuditEvent{At: t0.Add(6 * time.Minute), ActorKind: "anonymous",
		Action: "auth.login.failed", Outcome: store.AuditFailure}))(t)
	if string(same.Details) != "{}" {
		t.Fatalf("empty details stored as %q, want {}", same.Details)
	}

	list := must(a.List(ctx, store.AuditQuery{}))(t)
	if len(list) != 8 {
		t.Fatalf("listed %d events, want 8", len(list))
	}
	for i := 1; i < len(list); i++ {
		p, c := list[i-1], list[i]
		if c.At.After(p.At) || c.At.Equal(p.At) && c.ID > p.ID {
			t.Fatalf("events not newest first at %d: %v then %v", i, p.At, c.At)
		}
	}
	got := list[len(list)-1]
	if got.ID != all[0].ID || got.ActorID != "usr_a" || got.TargetID != "usr_t0" || got.RequestID != "req-0" ||
		got.IPPrefix != "192.0.2.0/24" || got.Outcome != store.AuditSuccess {
		t.Fatalf("oldest event = %+v", got)
	}
	var d map[string]string
	if err := json.Unmarshal(got.Details, &d); err != nil || d["role"] != "viewer" {
		t.Fatalf("details = %s (%v)", got.Details, err)
	}

	// Filters.
	if n := len(must(a.List(ctx, store.AuditQuery{ActorID: "usr_b"}))(t)); n != 3 {
		t.Fatalf("actor filter: %d events, want 3", n)
	}
	if n := len(must(a.List(ctx, store.AuditQuery{Action: "auth.login.failed"}))(t)); n != 1 {
		t.Fatalf("action filter: %d events, want 1", n)
	}
	if l := must(a.List(ctx, store.AuditQuery{TargetKind: "user", TargetID: "usr_t3"}))(t); len(l) != 1 || l[0].ID != all[3].ID {
		t.Fatalf("target filter: %+v", l)
	}
	from, to := t0.Add(2*time.Minute), t0.Add(4*time.Minute)
	if n := len(must(a.List(ctx, store.AuditQuery{From: &from, To: &to}))(t)); n != 2 {
		t.Fatalf("time filter: %d events, want 2 (from inclusive, to exclusive)", n)
	}

	// Cursor pagination visits every event once.
	seen := map[string]bool{}
	var before *store.AuditPosition
	for range 10 {
		page := must(a.List(ctx, store.AuditQuery{Limit: 3, Before: before}))(t)
		for _, e := range page {
			if seen[e.ID] {
				t.Fatalf("event %s listed twice", e.ID)
			}
			seen[e.ID] = true
		}
		if len(page) < 3 {
			break
		}
		last := page[len(page)-1]
		before = &store.AuditPosition{At: last.At, ID: last.ID}
	}
	if len(seen) != 8 {
		t.Fatalf("pages listed %d events, want 8", len(seen))
	}
	isErr(t, store.ErrInvalid)(a.List(ctx, store.AuditQuery{Limit: store.MaxAuditPage + 2}))

	// Pruning deletes only events before the cutoff, oldest first, at
	// most limit at a time.
	isErr(t, store.ErrInvalid)(a.PruneOlderThan(ctx, t0, 0))
	cutoff := t0.Add(5 * time.Minute)
	if n := must(a.PruneOlderThan(ctx, cutoff, 2))(t); n != 2 {
		t.Fatalf("first prune batch deleted %d, want 2", n)
	}
	if n := must(a.PruneOlderThan(ctx, cutoff, 100))(t); n != 3 {
		t.Fatalf("second prune batch deleted %d, want 3", n)
	}
	if n := must(a.PruneOlderThan(ctx, cutoff, 100))(t); n != 0 {
		t.Fatalf("third prune batch deleted %d, want 0", n)
	}
	left := must(a.List(ctx, store.AuditQuery{}))(t)
	if len(left) != 3 {
		t.Fatalf("%d events left after pruning, want 3", len(left))
	}
	for _, e := range left {
		if e.At.Before(cutoff) {
			t.Fatalf("event from %v survived the cutoff %v", e.At, cutoff)
		}
	}
}

// testAuditInWrite covers events carried by WithAudit: stored in the same
// transaction as the write they describe, never without it, and failing
// it when they can't be stored.
func testAuditInWrite(t *testing.T, s store.Store) {
	ctx := context.Background()
	a := s.Audit()
	ev := func(action string) store.AuditEvent {
		return store.AuditEvent{ActorKind: "user", ActorID: "usr_admin", Action: action, TargetKind: "user",
			Outcome: store.AuditSuccess, Details: []byte(`{"role":"viewer"}`)}
	}
	count := func(action string) int {
		return len(must(a.List(ctx, store.AuditQuery{Action: action}))(t))
	}

	// A committed write stores its event, with the new record as target.
	u := must(s.Users().Create(store.WithAudit(ctx, ev("user.created")), store.NewUser{Username: "audited",
		Role: store.RoleViewer, PasswordHash: "h"}))(t)
	l := must(a.List(ctx, store.AuditQuery{Action: "user.created"}))(t)
	if len(l) != 1 || l[0].TargetID != u.ID || l[0].ActorID != "usr_admin" {
		t.Fatalf("event of the committed write = %+v", l)
	}

	// A write that fails stores nothing.
	isErr(t, store.ErrConflict)(s.Users().Create(store.WithAudit(ctx, ev("user.created")),
		store.NewUser{Username: "audited", Role: store.RoleViewer, PasswordHash: "h"}))
	if n := count("user.created"); n != 1 {
		t.Fatalf("a failed write stored its event: %d events", n)
	}

	// An event that can't be stored fails the write: nothing changes.
	bad := ev("user.deleted")
	bad.Outcome = "unknown"
	if err := s.Users().Delete(store.WithAudit(ctx, bad), u.ID); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("delete with an invalid audit event = %v, want ErrInvalid", err)
	}
	boom := errors.New("synthetic audit failure")
	if err := s.Users().Delete(store.WithAuditError(ctx, boom), u.ID); err == nil {
		t.Fatal("delete with a failed audit event succeeded")
	}
	if _, err := s.Users().Get(ctx, u.ID); err != nil {
		t.Fatalf("user deleted although its audit event failed: %v", err)
	}

	// Only the first committed write of the context takes the events.
	both := store.WithAudit(ctx, ev("user.role_changed"))
	role := store.RoleOperator
	must(s.Users().Update(both, u.ID, store.UserPatch{Role: &role}))(t)
	role = store.RoleViewer
	must(s.Users().Update(both, u.ID, store.UserPatch{Role: &role}))(t)
	if n := count("user.role_changed"); n != 1 {
		t.Fatalf("one context stored its event %d times, want once", n)
	}

	// Several events of one write are all stored.
	ok(t, s.Users().Delete(store.WithAudit(ctx, ev("user.deleted"), ev("grant.removed")), u.ID))
	if count("user.deleted") != 1 || count("grant.removed") != 1 {
		t.Fatal("the events of one write were not all stored")
	}
}
