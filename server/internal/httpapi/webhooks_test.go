package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// hookSecret stands in for a webhook or bot token secret; no response may
// hold it.
const hookSecret = "SyntheticHookSecret0123456789abcdef"

func decodeDest(t *testing.T, w *httptest.ResponseRecorder) gen.Destination {
	t.Helper()
	var d gen.Destination
	if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
		t.Fatalf("%s: %v", w.Body, err)
	}
	return d
}

func noSecret(t *testing.T, what string, w *httptest.ResponseRecorder) {
	t.Helper()
	if b := w.Body.String(); strings.Contains(b, hookSecret) || strings.Contains(b, "987654321") {
		t.Fatalf("%s shows a secret: %s", what, b)
	}
}

// TestWebhookURLNeverReturned: webhook URLs and bot tokens are
// write-only. Create, get, list and change answer with a redacted target
// and secretSet; the store holds them sealed; a change that leaves the
// secret out keeps it. v3's GET /api/dashboard/alerts/webhooks returned
// every URL, Telegram bot tokens included.
func TestWebhookURLNeverReturned(t *testing.T) {
	x := newSite(t, siteOptions{alerts: true})
	admin := x.signIn(t, adminName, adminPassword)
	const token = "987654321:" + hookSecret
	bodies := []map[string]any{
		{"name": "ops discord", "type": "discord", "webhookUrl": "https://discord.example.test/api/webhooks/42/" + hookSecret},
		{"name": "ops hook", "type": "webhook", "webhookUrl": "https://hooks.example.test/in?key=" + hookSecret},
		{"name": "ops telegram", "type": "telegram", "botToken": token, "chatId": "-1001234567890"},
	}
	var ids []string
	for _, b := range bodies {
		w := x.do(t, http.MethodPost, "/api/v1/notifications/destinations", b, admin)
		if w.Code != http.StatusCreated {
			t.Fatalf("create %v = %d %s", b["name"], w.Code, w.Body)
		}
		noSecret(t, "create", w)
		d := decodeDest(t, w)
		if d.SecretSet == nil || !*d.SecretSet || !d.Enabled || d.Target.MustGet() == "" {
			t.Fatalf("created = %s", w.Body)
		}
		ids = append(ids, d.Id)
	}
	w := x.do(t, http.MethodGet, "/api/v1/notifications/destinations/"+ids[0], nil, admin)
	noSecret(t, "get", w)
	if d := decodeDest(t, w); d.Target.MustGet() != "https://discord.example.test/…/****" || !d.ChatId.IsNull() {
		t.Fatalf("discord = %s", w.Body)
	}
	w = x.do(t, http.MethodGet, "/api/v1/notifications/destinations/"+ids[2], nil, admin)
	if d := decodeDest(t, w); d.ChatId.MustGet() != "-1001234567890" || d.Target.MustGet() != "https://api.telegram.org/bot****" {
		t.Fatalf("telegram = %s", w.Body)
	}
	w = x.do(t, http.MethodGet, "/api/v1/notifications/destinations?limit=2", nil, admin)
	noSecret(t, "list", w)
	var page gen.DestinationPage
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || len(page.Items) != 2 || page.NextCursor.IsNull() {
		t.Fatalf("page = %s", w.Body)
	}
	w = x.do(t, http.MethodGet, "/api/v1/notifications/destinations?cursor="+page.NextCursor.MustGet(), nil, admin)
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || len(page.Items) != 1 || !page.NextCursor.IsNull() {
		t.Fatalf("second page = %s", w.Body)
	}

	// The store keeps every secret sealed.
	ds, err := x.store.Destinations().List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range ds {
		if strings.Contains(d.URL, hookSecret) || d.SecretKeyID == "" {
			t.Fatalf("stored = %+v", d)
		}
	}

	// A rename keeps the secret; a new chat keeps the token.
	w = x.do(t, http.MethodPatch, "/api/v1/notifications/destinations/"+ids[0], map[string]any{"name": "renamed"}, admin)
	noSecret(t, "rename", w)
	if w.Code != http.StatusOK || decodeDest(t, w).Name != "renamed" {
		t.Fatalf("rename = %d %s", w.Code, w.Body)
	}
	w = x.do(t, http.MethodPatch, "/api/v1/notifications/destinations/"+ids[2], map[string]any{"chatId": "@alerts_room"}, admin)
	if w.Code != http.StatusOK || decodeDest(t, w).ChatId.MustGet() != "@alerts_room" {
		t.Fatalf("new chat = %d %s", w.Code, w.Body)
	}
	for i, want := range map[int]string{0: "https://discord.example.test/api/webhooks/42/" + hookSecret, 2: token} {
		d, err := x.store.Destinations().Get(context.Background(), ids[i])
		if err != nil {
			t.Fatal(err)
		}
		set, err := x.channels.Open(d)
		if err != nil || (set.URL != want && set.BotToken != want) {
			t.Fatalf("secret after the change = %+v %v", set, err)
		}
	}

	// Refused settings name their field and echo nothing.
	for _, c := range []struct {
		body  map[string]any
		field string
	}{
		{map[string]any{"name": "x", "type": "webhook", "webhookUrl": "http://hooks.example.test/" + hookSecret}, "webhookUrl"},
		{map[string]any{"name": "x", "type": "webhook", "webhookUrl": "https://127.0.0.1/" + hookSecret}, "webhookUrl"},
		{map[string]any{"name": "x", "type": "telegram", "botToken": "nope/" + hookSecret, "chatId": "1"}, "botToken"},
		{map[string]any{"name": "x", "type": "apprise", "webhookUrl": "https://apprise.example.test/" + hookSecret}, "webhookUrl"},
		{map[string]any{"name": "x", "type": "slack", "botToken": "1:" + hookSecret}, "botToken"},
		{map[string]any{"name": "", "type": "webhook", "webhookUrl": "https://hooks.example.test/" + hookSecret}, "name"},
	} {
		w := x.do(t, http.MethodPost, "/api/v1/notifications/destinations", c.body, admin)
		noSecret(t, "refusal", w)
		if e := decodeErrorBody(t, w.Body.Bytes()); w.Code != http.StatusUnprocessableEntity || e.Details == nil || (*e.Details)["field"] != c.field {
			t.Fatalf("create %v = %d %s, want 422 on %s", c.body, w.Code, w.Body, c.field)
		}
	}
	// Slack and Apprise URLs are write-only too.
	for _, b := range []map[string]any{
		{"name": "ops slack", "type": "slack", "webhookUrl": "https://hooks.slack.example.test/services/T0/B0/" + hookSecret},
		{"name": "ops apprise", "type": "apprise", "webhookUrl": "https://apprise.example.test/notify/" + hookSecret},
	} {
		w := x.do(t, http.MethodPost, "/api/v1/notifications/destinations", b, admin)
		noSecret(t, "create", w)
		if d := decodeDest(t, w); w.Code != http.StatusCreated || string(d.Type) != b["type"] || !strings.HasSuffix(d.Target.MustGet(), "/…/****") {
			t.Fatalf("create %v = %d %s", b["name"], w.Code, w.Body)
		}
	}
	if w := x.do(t, http.MethodPost, "/api/v1/notifications/destinations",
		map[string]any{"name": "x", "type": "webhook", "url": "https://hooks.example.test/x"}, admin); w.Code != http.StatusBadRequest {
		t.Fatalf("v3 field name = %d %s", w.Code, w.Body)
	}

	// Delete removes it; a second delete is 404.
	if w := x.do(t, http.MethodDelete, "/api/v1/notifications/destinations/"+ids[1], nil, admin); w.Code != http.StatusNoContent {
		t.Fatalf("delete = %d %s", w.Code, w.Body)
	}
	if w := x.do(t, http.MethodDelete, "/api/v1/notifications/destinations/"+ids[1], nil, admin); w.Code != http.StatusNotFound {
		t.Fatalf("second delete = %d %s", w.Code, w.Body)
	}
	if logs := x.logs.String(); strings.Contains(logs, hookSecret) {
		t.Fatalf("logs show a secret:\n%s", logs)
	}
}

// TestTestSendGuarded: a test message needs notifications:write, goes
// through the same address guard as alerts, is limited per caller, and
// stores nothing.
func TestTestSendGuarded(t *testing.T) {
	var hits atomic.Int64
	recv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer recv.Close()
	port := recv.URL[strings.LastIndex(recv.URL, ":")+1:]

	x := newSite(t, siteOptions{alerts: true})
	admin := x.signIn(t, adminName, adminPassword)
	x.createUserRole(t, admin, "operator-n", userPassword, "operator")
	op := x.signIn(t, "operator-n", userPassword)

	draft := map[string]any{"name": "draft", "type": "webhook", "webhookUrl": "https://127.0.0.1:" + port + "/hook/" + hookSecret}
	if w := x.do(t, http.MethodPost, "/api/v1/notifications/destinations/test", draft, op); w.Code != http.StatusForbidden {
		t.Fatalf("operator test = %d %s", w.Code, w.Body)
	}
	if w := x.do(t, http.MethodPost, "/api/v1/notifications/destinations", draft, op); w.Code != http.StatusForbidden {
		t.Fatalf("operator create = %d %s", w.Code, w.Body)
	}
	if w := x.do(t, http.MethodGet, "/api/v1/notifications/destinations", nil, op); w.Code != http.StatusOK {
		t.Fatalf("operator list = %d %s", w.Code, w.Body)
	}

	// The guard refuses the loopback receiver.
	w := x.do(t, http.MethodPost, "/api/v1/notifications/destinations/test", draft, admin)
	noSecret(t, "blocked test", w)
	var res gen.DeliveryTestResult
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil || w.Code != http.StatusOK || res.Ok ||
		res.Error.MustGet() != "delivery_blocked" || !res.StatusCode.IsNull() {
		t.Fatalf("blocked test = %d %s", w.Code, w.Body)
	}
	if hits.Load() != 0 {
		t.Fatalf("receiver got %d requests", hits.Load())
	}

	// A saved destination on a site that allows private targets reaches
	// the receiver; the stored settings are used.
	y := newSite(t, siteOptions{alerts: true, allowPrivateHooks: true})
	yAdmin := y.signIn(t, adminName, adminPassword)
	d, err := y.store.Destinations().Create(context.Background(), store.DestinationInput{Name: "local", Type: store.DestinationWebhook,
		URL: recv.URL + "/hook", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	w = y.do(t, http.MethodPost, "/api/v1/notifications/destinations/"+d.ID+"/test", nil, yAdmin)
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil || !res.Ok || res.StatusCode.MustGet() != 204 ||
		res.DurationMs.IsNull() || !res.Error.IsNull() || !res.Message.IsNull() {
		t.Fatalf("saved test = %d %s", w.Code, w.Body)
	}
	if hits.Load() != 1 {
		t.Fatalf("receiver got %d requests, want 1", hits.Load())
	}
	if its, err := y.store.Outbox().List(context.Background(), store.OutboxQuery{Limit: 10}); err != nil || len(its) != 0 {
		t.Fatalf("a test left outbox items: %v %v", its, err)
	}

	// Five tests at once, then one every TestSendEvery.
	limited := 0
	for range 8 {
		w := y.do(t, http.MethodPost, "/api/v1/notifications/destinations/"+d.ID+"/test", nil, yAdmin)
		if w.Code == http.StatusTooManyRequests {
			limited++
			if w.Header().Get("Retry-After") == "" {
				t.Fatal("429 without Retry-After")
			}
		}
	}
	if limited != 4 {
		t.Fatalf("%d of 8 more tests were limited, want 4", limited)
	}
	if w := y.do(t, http.MethodPost, "/api/v1/notifications/destinations/dst_missing/test", nil, yAdmin); w.Code != http.StatusNotFound {
		t.Fatalf("test of a missing destination = %d", w.Code)
	}
}
