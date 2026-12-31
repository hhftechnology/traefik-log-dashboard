package delivery_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/delivery"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

func wantState(t *testing.T, it store.OutboxItem, state string) {
	t.Helper()
	if it.State != state {
		t.Fatalf("item to %s is %s (%q), want %s", it.DestinationID, it.State, it.LastError, state)
	}
}

func wantCount(t *testing.T, r *receiver, path string, all, ok int) {
	t.Helper()
	if a, o := r.count(path); a != all || o != ok {
		t.Fatalf("%s got %d requests (%d accepted), want %d (%d accepted)", path, a, o, all, ok)
	}
}

// One breach to three destinations where the second fails at first:
// after the retry each destination has exactly one accepted request, and
// the first and third were not sent again (v3 sent synchronously in the
// cycle and wrote history afterwards, so a failure or a crash in between
// lost or repeated notifications).
func TestPartialFailureNoResend(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		d1, d2, d3 := e.dest("one"), e.dest("two"), e.dest("three")
		e.recv.set("two", 503)
		r := e.rule(d1, d2, d3)
		e.raise(e.st, r, day.Add(11*time.Hour+55*time.Minute))
		w := e.worker(e.st, "worker-a", false)
		if n := e.step(w); n != 3 {
			t.Fatalf("first step sent %d items, want 3", n)
		}
		wantState(t, e.item(d1), store.OutboxSucceeded)
		wantState(t, e.item(d3), store.OutboxSucceeded)
		it := e.item(d2)
		wantState(t, it, store.OutboxRetryable)
		if want := e.clock.Now().Add(delivery.DefaultBaseDelay); !it.NextAttemptAt.Equal(want) {
			t.Fatalf("retry due at %s, want %s", it.NextAttemptAt, want)
		}
		if n := e.step(w); n != 0 {
			t.Fatalf("a step before the retry is due sent %d items", n)
		}
		e.clock.Set(it.NextAttemptAt)
		if n := e.step(w); n != 1 {
			t.Fatalf("retry step sent %d items, want 1", n)
		}
		for i := 0; i < 3; i++ {
			e.clock.Set(e.clock.Now().Add(time.Hour))
			e.step(w)
		}
		wantCount(t, e.recv, "one", 1, 1)
		wantCount(t, e.recv, "two", 2, 1)
		wantCount(t, e.recv, "three", 1, 1)
		wantState(t, e.item(d2), store.OutboxSucceeded)
		as := e.attempts(e.item(d2).ID)
		if len(as) != 2 || as[0].Outcome != store.AttemptRetryable || as[0].StatusClass != "5xx" ||
			as[1].Outcome != store.AttemptSuccess || as[1].StatusClass != "2xx" {
			t.Fatalf("attempts %+v", as)
		}
		keys := map[string]bool{}
		for _, q := range e.recv.requests() {
			keys[q.path+" "+q.key] = true
		}
		if len(keys) != 3 {
			t.Fatalf("the retry used another idempotency key: %v", keys)
		}
	})
}

// The process stops after the event and its outbox items commit, before
// anything is sent: the next process delivers them, once.
func TestRestartDeliversPending(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		d1, d2 := e.dest("one"), e.dest("two")
		r := e.rule(d1, d2)
		first := e.open(t)
		e.raise(first, r, day.Add(11*time.Hour+55*time.Minute))
		if err := first.Close(); err != nil {
			t.Fatal(err)
		}
		second := e.open(t)
		w := e.worker(second, "worker-after-restart", false)
		if n := e.step(w); n != 2 {
			t.Fatalf("after the restart the worker sent %d items, want 2", n)
		}
		e.clock.Set(e.clock.Now().Add(time.Hour))
		e.step(w)
		wantCount(t, e.recv, "one", 1, 1)
		wantCount(t, e.recv, "two", 1, 1)
	})
}

func TestEnqueueIdempotent(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := context.Background()
		d1, d2 := e.dest("one"), e.dest("two")
		off := e.dest("off")
		if _, err := e.st.Destinations().Update(ctx, off, store.DestinationInput{Name: "off",
			Type: store.DestinationWebhook, URL: e.recv.url("off"), Enabled: false}); err != nil {
			t.Fatal(err)
		}
		r := e.rule(d1, d2, off)
		end := day.Add(11*time.Hour + 55*time.Minute)
		ev := store.AlertEvent{ID: "evt_synthetic", RuleID: r.ID, RuleName: r.Name, AgentID: e.agent, Kind: r.TriggerType,
			WindowStart: end.Add(-5 * time.Minute), WindowEnd: end, Complete: true, Payload: "{}"}
		commit := store.AlertCommit{State: store.AlertState{RuleID: r.ID, AgentID: e.agent, Status: store.AlertBreached,
			Since: end, WindowEnd: end, FiredWindowEnd: end}, EvaluatedAt: e.clock.Now(), Triggered: true}
		var second int
		err := e.st.AlertStates().Commit(ctx, commit, func(tx store.AlertTx) error {
			if err := (delivery.Outbox{}).Enqueue(ctx, tx, ev); err != nil {
				return err
			}
			// Enqueueing the same event again adds nothing.
			var err error
			second, err = tx.EnqueueDeliveries(ctx, ev)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		if second != 0 {
			t.Fatalf("second enqueue added %d items", second)
		}
		its := e.items(store.OutboxQuery{RuleID: r.ID})
		if len(its) != 2 {
			t.Fatalf("%d items, want 2 (the disabled destination gets none)", len(its))
		}
		for _, it := range its {
			if it.IdempotencyKey != store.IdempotencyKey(r.ID, e.agent, end, it.DestinationID) || it.State != store.OutboxPending {
				t.Fatalf("item %+v", it)
			}
		}
		// The same window committed again is refused as a whole: no
		// second event and no second set of items.
		commit.Prev = end
		err = e.st.AlertStates().Commit(ctx, commit, func(tx store.AlertTx) error {
			return (delivery.Outbox{}).Enqueue(ctx, tx, ev)
		})
		if !errors.Is(err, store.ErrConflict) {
			t.Fatalf("repeated window: %v, want a conflict", err)
		}
		if n := len(e.items(store.OutboxQuery{RuleID: r.ID})); n != 2 {
			t.Fatalf("%d items after a repeated window, want 2", n)
		}
	})
}

func TestRetryBackoffBounded(t *testing.T) {
	b := delivery.Backoff{Rand: func() float64 { return 1 }}
	lo := delivery.Backoff{Rand: func() float64 { return 0 }}
	prev := time.Duration(0)
	for attempt := 1; attempt <= 20; attempt++ {
		hi, low := b.Delay(attempt, 0), lo.Delay(attempt, 0)
		if hi > delivery.DefaultMaxDelay || hi < prev || low < hi/2 || low < delivery.DefaultBaseDelay/2 {
			t.Fatalf("attempt %d: delay %s to %s (previous %s)", attempt, low, hi, prev)
		}
		prev = hi
	}
	if got := b.Delay(1, 0); got != delivery.DefaultBaseDelay {
		t.Fatalf("first delay %s", got)
	}
	if got := b.Delay(40, 0); got != delivery.DefaultMaxDelay {
		t.Fatalf("capped delay %s", got)
	}
	if got := lo.Delay(1, 5*time.Minute); got != 5*time.Minute {
		t.Fatalf("retry-after not honored: %s", got)
	}
	if got := lo.Delay(1, 3*time.Hour); got != delivery.DefaultMaxDelay {
		t.Fatalf("retry-after not capped: %s", got)
	}
	// Spread: with random jitter delays differ.
	r := delivery.Backoff{}
	seen := map[time.Duration]bool{}
	for range 50 {
		seen[r.Delay(3, 0)] = true
	}
	if len(seen) < 2 {
		t.Fatal("no jitter")
	}

	each(t, func(t *testing.T, e *env) {
		d := e.dest("down")
		e.recv.set("down", 503, 503, 503, 503)
		e.raise(e.st, e.rule(d), day.Add(11*time.Hour+55*time.Minute))
		w := e.worker(e.st, "worker-a", false)
		for attempt := 1; attempt <= 4; attempt++ {
			before := e.clock.Now()
			if n := e.step(w); n != 1 {
				t.Fatalf("attempt %d: sent %d", attempt, n)
			}
			it := e.item(d)
			if want := before.Add(b.Delay(attempt, 0)); !it.NextAttemptAt.Equal(want) {
				t.Fatalf("attempt %d due again at %s, want %s", attempt, it.NextAttemptAt, want)
			}
			e.clock.Set(it.NextAttemptAt)
		}
		e.step(w)
		wantState(t, e.item(d), store.OutboxSucceeded)
		wantCount(t, e.recv, "down", 5, 1)
	})
}

func TestMaxAttemptsPermanentFailure(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		d := e.dest("down")
		e.recv.set("down", 503, 503, 503, 503, 503, 503, 503, 503, 503, 503)
		e.raise(e.st, e.rule(d), day.Add(11*time.Hour+55*time.Minute))
		w := e.worker(e.st, "worker-a", false)
		w.MaxAttempts = 3
		for range 6 {
			e.step(w)
			e.clock.Set(e.clock.Now().Add(delivery.DefaultMaxDelay))
		}
		it := e.item(d)
		wantState(t, it, store.OutboxPermanent)
		if it.Attempts != 3 || !strings.HasPrefix(it.LastError, "gave up after 3 attempts") {
			t.Fatalf("item %+v", it)
		}
		wantCount(t, e.recv, "down", 3, 0)
		// A 4xx other than 408 and 429 fails at once.
		d4 := e.dest("gone")
		e.recv.set("gone", 410)
		e.raise(e.st, e.rule(d4), day.Add(11*time.Hour+55*time.Minute))
		e.step(w)
		e.clock.Set(e.clock.Now().Add(time.Hour))
		e.step(w)
		wantState(t, e.item(d4), store.OutboxPermanent)
		wantCount(t, e.recv, "gone", 1, 0)
	})
}

// A worker that began a send and died: once its lease expires the item
// is uncertain and not sent again, since the receiver may have it. A
// channel whose receiver drops a repeated idempotency key gets it again,
// with the same key.
func TestLeaseExpiryMarksUncertain(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := context.Background()
		d := e.dest("hook")
		e.raise(e.st, e.rule(d), day.Add(11*time.Hour+55*time.Minute))
		ob := e.st.Outbox()
		claim := store.OutboxClaim{Owner: "crashed", Now: e.clock.Now(), Lease: time.Minute, Limit: 4,
			Types: []string{store.DestinationWebhook}}
		got, err := ob.Claim(ctx, claim)
		if err != nil || len(got) != 1 {
			t.Fatalf("claim: %v, %d items", err, len(got))
		}
		if got[0].Destination.URL != e.recv.url("hook") || got[0].Event.Payload != `{"synthetic":true}` {
			t.Fatalf("claimed %+v", got[0])
		}
		if _, err := ob.Begin(ctx, got[0].Item.ID, "crashed", e.clock.Now()); err != nil {
			t.Fatal(err)
		}
		w := e.worker(e.st, "worker-b", false)
		if n := e.step(w); n != 0 {
			t.Fatalf("an item in flight was claimed again: %d", n)
		}
		e.clock.Set(e.clock.Now().Add(time.Minute))
		e.step(w)
		it := e.item(d)
		wantState(t, it, store.OutboxUncertain)
		as := e.attempts(it.ID)
		if len(as) != 1 || as[0].Outcome != store.AttemptUncertain || as[0].StatusClass != "lease_expired" {
			t.Fatalf("attempts %+v", as)
		}
		for range 3 {
			e.clock.Set(e.clock.Now().Add(time.Hour))
			e.step(w)
		}
		wantState(t, e.item(d), store.OutboxUncertain)
		wantCount(t, e.recv, "hook", 0, 0)

		// The crashed worker's late answer still settles it.
		err = ob.Finish(ctx, store.OutboxFinish{ID: it.ID, Owner: "crashed", State: store.OutboxSucceeded,
			Attempt: store.DeliveryAttempt{ItemID: it.ID, Attempt: 1, StartedAt: e.clock.Now(), FinishedAt: e.clock.Now(),
				Outcome: store.AttemptSuccess, StatusClass: "2xx"}})
		if err != nil {
			t.Fatal(err)
		}
		wantState(t, e.item(d), store.OutboxSucceeded)

		// With an idempotent receiver an uncertain item is sent again.
		d2 := e.dest("idem")
		e.raise(e.st, e.rule(d2), day.Add(11*time.Hour+55*time.Minute))
		got, err = ob.Claim(ctx, store.OutboxClaim{Owner: "crashed", Now: e.clock.Now(), Lease: time.Minute, Limit: 4,
			Types: []string{store.DestinationWebhook}})
		if err != nil || len(got) != 1 {
			t.Fatalf("claim: %v, %d", err, len(got))
		}
		if _, err := ob.Begin(ctx, got[0].Item.ID, "crashed", e.clock.Now()); err != nil {
			t.Fatal(err)
		}
		e.clock.Set(e.clock.Now().Add(time.Minute))
		wi := e.worker(e.st, "worker-c", true)
		if n := e.step(wi); n != 1 {
			t.Fatalf("idempotent resend sent %d", n)
		}
		it2 := e.item(d2)
		wantState(t, it2, store.OutboxSucceeded)
		wantCount(t, e.recv, "idem", 1, 1)
		if q := e.recv.requests(); q[len(q)-1].key != it2.IdempotencyKey || it2.Attempts != 2 {
			t.Fatalf("resend key %q attempts %d, want %q and 2", q[len(q)-1].key, it2.Attempts, it2.IdempotencyKey)
		}
		if err := ob.Finish(ctx, store.OutboxFinish{ID: it2.ID, Owner: "crashed", State: store.OutboxSucceeded,
			Attempt: store.DeliveryAttempt{Attempt: 1, Outcome: store.AttemptSuccess}}); !errors.Is(err, store.ErrConflict) {
			t.Fatalf("late finish after a resend: %v, want a conflict", err)
		}
	})
}

// Two processes on one store, each with its own worker, deliver every
// notification exactly once and never send two at once to one
// destination.
func TestConcurrentWorkersSingleDelivery(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		dests := []string{e.dest("one"), e.dest("two"), e.dest("three")}
		r := e.rule(dests...)
		for i := range 12 {
			e.raise(e.st, r, day.Add(11*time.Hour+time.Duration(i)*time.Minute))
		}
		other := e.open(t)
		workers := []*delivery.Worker{e.worker(e.st, "process-a", false), e.worker(other, "process-b", false)}
		for round := 0; round < 40; round++ {
			var wg sync.WaitGroup
			for _, w := range workers {
				wg.Go(func() {
					if _, err := w.Step(context.Background()); err != nil {
						t.Error(err)
					}
				})
			}
			wg.Wait()
			if len(e.items(store.OutboxQuery{State: store.OutboxPending})) == 0 {
				break
			}
		}
		seen := map[string]int{}
		for _, q := range e.recv.requests() {
			seen[q.path+" "+q.key]++
		}
		if len(seen) != 36 {
			t.Fatalf("%d distinct notifications delivered, want 36", len(seen))
		}
		for k, n := range seen {
			if n != 1 {
				t.Fatalf("%s delivered %d times", k, n)
			}
		}
		for _, it := range e.items(store.OutboxQuery{Limit: 1000}) {
			wantState(t, it, store.OutboxSucceeded)
		}
		e.recv.mu.Lock()
		defer e.recv.mu.Unlock()
		for p, n := range e.recv.maxIn {
			if n > 1 {
				t.Fatalf("%s had %d sends at once", p, n)
			}
		}
	})
}

func TestRuleDeletedPendingCancelled(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := context.Background()
		d1, d2 := e.dest("one"), e.dest("two")
		r := e.rule(d1, d2)
		e.raise(e.st, r, day.Add(11*time.Hour+55*time.Minute))
		if err := e.st.AlertRules().Delete(ctx, r.ID); err != nil {
			t.Fatal(err)
		}
		w := e.worker(e.st, "worker-a", false)
		if n := e.step(w); n != 0 {
			t.Fatalf("sent %d items of a deleted rule", n)
		}
		for _, d := range []string{d1, d2} {
			it := e.item(d)
			wantState(t, it, store.OutboxCancelled)
			if it.LastError != "rule deleted" || it.RuleID != r.ID {
				t.Fatalf("item %+v", it)
			}
		}
		// A deleted or disabled destination cancels its waiting items too.
		r2 := e.rule(d1, d2)
		e.raise(e.st, r2, day.Add(11*time.Hour+55*time.Minute))
		if err := e.st.Destinations().Delete(ctx, d1); err != nil {
			t.Fatal(err)
		}
		if _, err := e.st.Destinations().Update(ctx, d2, store.DestinationInput{Name: "two",
			Type: store.DestinationWebhook, URL: e.recv.url("two"), Enabled: false}); err != nil {
			t.Fatal(err)
		}
		e.step(w)
		for _, it := range e.items(store.OutboxQuery{RuleID: r2.ID}) {
			wantState(t, it, store.OutboxCancelled)
		}
		wantCount(t, e.recv, "one", 0, 0)
		wantCount(t, e.recv, "two", 0, 0)
	})
}

// Shutdown stops claiming, lets a send in flight finish within the grace
// period, cancels one that outlasts it (uncertain: the receiver may have
// it) and returns claims that never began sending.
func TestShutdownReleasesClaims(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx := context.Background()
		slow, stuck := e.dest("slow"), e.dest("stuck")
		// The worker has no Telegram sender, so only the test claims this
		// one (in the worker's name).
		idleDest, err := e.st.Destinations().Create(ctx, store.DestinationInput{Name: "idle",
			Type: store.DestinationTelegram, URL: e.recv.url("idle"), Enabled: true})
		if err != nil {
			t.Fatal(err)
		}
		idle := idleDest.ID
		e.raise(e.st, e.rule(slow, stuck), day.Add(11*time.Hour+55*time.Minute))
		release, never := make(chan struct{}), make(chan struct{})
		e.recv.mu.Lock()
		e.recv.block["slow"] = release
		e.recv.block["stuck"] = never
		e.recv.mu.Unlock()
		// The receiver may not notice the cancelled request; let its
		// handler end before the test server closes.
		t.Cleanup(func() { close(never) })

		w := e.worker(e.st, "worker-a", false)
		w.Poll, w.ShutdownGrace = 10*time.Millisecond, 500*time.Millisecond
		runCtx, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { w.Run(runCtx); close(done) }()
		for range 2 {
			select {
			case <-e.recv.started:
			case <-time.After(10 * time.Second):
				t.Fatal("sends did not start")
			}
		}
		// An item claimed by this worker that has not begun sending.
		e.raise(e.st, e.rule(idle), day.Add(11*time.Hour+55*time.Minute))
		if got, err := e.st.Outbox().Claim(ctx, store.OutboxClaim{Owner: "worker-a", Now: e.clock.Now(), Lease: time.Hour,
			Limit: 1, Types: []string{store.DestinationTelegram}}); err != nil || len(got) != 1 {
			t.Fatalf("claim: %v, %d items", err, len(got))
		}
		stop()
		time.Sleep(50 * time.Millisecond)
		close(release)
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("worker did not stop")
		}
		wantState(t, e.item(slow), store.OutboxSucceeded)
		it := e.item(stuck)
		wantState(t, it, store.OutboxUncertain)
		if as := e.attempts(it.ID); len(as) != 1 || as[0].StatusClass != "canceled" {
			t.Fatalf("attempts %+v", as)
		}
		it = e.item(idle)
		wantState(t, it, store.OutboxPending)
		if it.LeaseOwner != "" || it.Attempts != 0 {
			t.Fatalf("released item %+v", it)
		}
		wantCount(t, e.recv, "idle", 0, 0)
	})
}

// Attempts and logs keep a redacted error: never the destination URL, a
// token or the payload.
func TestAttemptsRedacted(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		d := e.dest("drop")
		e.recv.set("drop", 0, 0)
		e.raise(e.st, e.rule(d), day.Add(11*time.Hour+55*time.Minute))
		w := e.worker(e.st, "worker-a", false)
		e.step(w)
		it := e.item(d)
		wantState(t, it, store.OutboxRetryable)
		as := e.attempts(it.ID)
		if len(as) != 1 || as[0].StatusClass != "network" || as[0].Error == "" {
			t.Fatalf("attempts %+v", as)
		}
		host := strings.TrimPrefix(e.recv.srv.URL, "http://")
		for name, text := range map[string]string{"attempt": as[0].Error, "item": it.LastError, "log": e.recv.logText()} {
			for _, leak := range []string{secretToken, host, "token=", "synthetic"} {
				if strings.Contains(text, leak) {
					t.Fatalf("%s text contains %q: %s", name, leak, text)
				}
			}
		}
	})
	if got := delivery.Redact(errors.New(`Post "https://discord.example.test/api/webhooks/123/abcdefghijklmnopqrstuvwxyz0123": EOF`)); strings.Contains(got, "discord") || strings.Contains(got, "abcdef") {
		t.Fatalf("redacted %q", got)
	}
	if got := delivery.Redact(errors.New("bot 123456789:AAHsyntheticTelegramBotToken_abcdef refused")); strings.Contains(got, "AAH") {
		t.Fatalf("redacted %q", got)
	}
}
