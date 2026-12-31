package delivery_test

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/delivery"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// sealedDest stores a destination of the type whose secret is sealed by
// c, as the API stores it.
func sealedDest(t *testing.T, e *env, c *delivery.Channels, name string, set delivery.Settings) string {
	t.Helper()
	id := store.NewID("dst_")
	sealed, keyID, target, err := c.Seal(id, set)
	if err != nil {
		t.Fatal(err)
	}
	d, err := e.st.Destinations().Create(context.Background(), store.DestinationInput{ID: id, Name: name, Type: set.Type,
		URL: sealed, Enabled: true, ChatID: set.ChatID, SecretKeyID: keyID, Target: target})
	if err != nil {
		t.Fatal(err)
	}
	if d.ID != id || strings.Contains(d.URL, secretToken) {
		t.Fatalf("stored destination = %+v", d)
	}
	return id
}

func (e *env) channelWorker(c *delivery.Channels) *delivery.Worker {
	return &delivery.Worker{Store: e.st, Owner: "worker-c", Now: e.clock.Now, Logger: e.recv.logger,
		Senders: c.Senders(), Backoff: delivery.Backoff{Rand: func() float64 { return 1 }}}
}

// TestRetryAfterHonored: a 429 or 503 with Retry-After, in seconds or as
// an HTTP date, sets the next attempt that far ahead when it is later
// than the backoff, and never past the backoff's cap.
func TestRetryAfterHonored(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		var step atomic.Int64
		hook := newHook(t, func(w http.ResponseWriter, _ *http.Request) {
			switch step.Add(1) {
			case 1:
				w.Header().Set("Retry-After", "120")
				w.WriteHeader(http.StatusTooManyRequests)
			case 2:
				w.Header().Set("Retry-After", e.clock.Now().Add(10*time.Minute).UTC().Format(http.TimeFormat))
				w.WriteHeader(http.StatusServiceUnavailable)
			case 3:
				w.Header().Set("Retry-After", "7200")
				w.WriteHeader(http.StatusTooManyRequests)
			default:
				w.WriteHeader(http.StatusOK)
			}
		})
		c := &delivery.Channels{Guard: &delivery.Guard{AllowPrivate: true}, Key: testKey(t, 7), Now: e.clock.Now}
		d := sealedDest(t, e, c, "hook", delivery.Settings{Type: store.DestinationWebhook, URL: hook.URL + "/hook/" + secretToken})
		e.raise(e.st, e.rule(d), day.Add(11*time.Hour+55*time.Minute))
		w := e.channelWorker(c)
		for i, want := range []time.Duration{120 * time.Second, 10 * time.Minute, delivery.DefaultMaxDelay} {
			before := e.clock.Now()
			if n := e.step(w); n != 1 {
				t.Fatalf("attempt %d: step sent %d", i+1, n)
			}
			it := e.item(d)
			wantState(t, it, store.OutboxRetryable)
			if got := it.NextAttemptAt.Sub(before); got != want {
				t.Fatalf("attempt %d: next attempt in %s, want %s", i+1, got, want)
			}
			e.clock.Set(it.NextAttemptAt)
		}
		e.step(w)
		wantState(t, e.item(d), store.OutboxSucceeded)
	})
}

// TestSecretsRedactedInAttemptsAndLogs: a webhook URL and a bot token
// that receivers echo back, or that a failed connection would quote, never
// reach an attempt's stored error or the log; the store keeps them sealed.
func TestSecretsRedactedInAttemptsAndLogs(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		echo := newHook(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte("bad hook " + r.URL.RequestURI()))
		})
		const token = "123456789:" + secretToken
		c := &delivery.Channels{Guard: &delivery.Guard{AllowPrivate: true}, Key: testKey(t, 9), Now: e.clock.Now,
			Endpoint: func(u string) string { return strings.Replace(u, delivery.TelegramAPI, echo.URL, 1) }}
		hook := sealedDest(t, e, c, "hook", delivery.Settings{Type: store.DestinationWebhook,
			URL: echo.URL + "/hook/" + secretToken + "?sig=" + secretToken})
		tg := sealedDest(t, e, c, "telegram", delivery.Settings{Type: store.DestinationTelegram, BotToken: token, ChatID: "-100123"})
		gone := sealedDest(t, e, c, "gone", delivery.Settings{Type: store.DestinationDiscord,
			URL: "http://127.0.0.1:1/api/webhooks/1/" + secretToken})
		e.raise(e.st, e.rule(hook, tg, gone), day.Add(11*time.Hour+55*time.Minute))
		w := e.channelWorker(c)
		if n := e.step(w); n != 3 {
			t.Fatalf("step sent %d, want 3", n)
		}
		for _, d := range []string{hook, tg, gone} {
			it := e.item(d)
			as := e.attempts(it.ID)
			if len(as) != 1 || as[0].Error == "" {
				t.Fatalf("%s attempts = %+v", d, as)
			}
			if strings.Contains(as[0].Error, secretToken) || strings.Contains(as[0].Error, "123456789") {
				t.Fatalf("%s attempt error shows the secret: %q", d, as[0].Error)
			}
		}
		wantState(t, e.item(hook), store.OutboxPermanent)
		wantState(t, e.item(tg), store.OutboxPermanent)
		wantState(t, e.item(gone), store.OutboxRetryable)
		if echo.hits.Load() != 2 {
			t.Fatalf("receiver got %d requests, want 2", echo.hits.Load())
		}
		if logs := e.recv.logText(); strings.Contains(logs, secretToken) || !strings.Contains(logs, "alert delivery attempt failed") {
			t.Fatalf("logs:\n%s", logs)
		}
		ds, err := e.st.Destinations().List(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range ds {
			if strings.Contains(d.URL, secretToken) || d.SecretKeyID == "" || strings.Contains(d.Target, secretToken) {
				t.Fatalf("stored destination = %+v", d)
			}
		}
		if n, err := e.st.Destinations().SecretsNotUnder(context.Background(), testKey(t, 9).ID()); err != nil || n != 0 {
			t.Fatalf("secrets under another key = %d %v", n, err)
		}
		if n, err := e.st.Destinations().SecretsNotUnder(context.Background(), ""); err != nil || n != 3 {
			t.Fatalf("sealed secrets = %d %v", n, err)
		}
	})
}

// TestNoKeyWaits: without the secret key a send is retryable, so a
// restart with the key can still deliver within the item's age limit.
func TestNoKeyWaits(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		hook := newHook(t, nil)
		sealer := &delivery.Channels{Guard: &delivery.Guard{AllowPrivate: true}, Key: testKey(t, 3), Now: e.clock.Now}
		d := sealedDest(t, e, sealer, "hook", delivery.Settings{Type: store.DestinationWebhook, URL: hook.URL + "/x"})
		e.raise(e.st, e.rule(d), day.Add(11*time.Hour+55*time.Minute))
		w := e.channelWorker(&delivery.Channels{Guard: &delivery.Guard{AllowPrivate: true}, Now: e.clock.Now})
		e.step(w)
		wantState(t, e.item(d), store.OutboxRetryable)
		if hook.hits.Load() != 0 {
			t.Fatal("sent without the key")
		}
		e.clock.Set(e.item(d).NextAttemptAt)
		e.step(e.channelWorker(sealer))
		wantState(t, e.item(d), store.OutboxSucceeded)
	})
}
