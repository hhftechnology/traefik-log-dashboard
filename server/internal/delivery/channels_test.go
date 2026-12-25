package delivery_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/delivery"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/identity"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// stubResolver answers each host from a script: the first lookup gets the
// first answer, and so on, the last answer repeating.
type stubResolver struct {
	mu      sync.Mutex
	answers map[string][][]netip.Addr
	calls   map[string]int
}

func newResolver() *stubResolver {
	return &stubResolver{answers: map[string][][]netip.Addr{}, calls: map[string]int{}}
}

func (r *stubResolver) set(host string, answers ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out [][]netip.Addr
	for _, a := range answers {
		out = append(out, []netip.Addr{netip.MustParseAddr(a)})
	}
	r.answers[host] = out
}

func (r *stubResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	as := r.answers[host]
	if len(as) == 0 {
		return nil, errors.New("no such host")
	}
	i := min(r.calls[host], len(as)-1)
	r.calls[host]++
	return as[i], nil
}

// hookServer is a local receiver that records each request.
type hookServer struct {
	*httptest.Server
	mu     sync.Mutex
	bodies []string
	heads  []http.Header
	paths  []string
	hits   atomic.Int64
}

func newHook(t *testing.T, h func(w http.ResponseWriter, r *http.Request)) *hookServer {
	s := &hookServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.hits.Add(1)
		b, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.bodies = append(s.bodies, string(b))
		s.heads = append(s.heads, r.Header.Clone())
		s.paths = append(s.paths, r.URL.RequestURI())
		s.mu.Unlock()
		r.Body = io.NopCloser(bytes.NewReader(b))
		if h != nil {
			h(w, r)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *hookServer) port() string { return s.URL[strings.LastIndex(s.URL, ":")+1:] }

func testKey(t *testing.T, seed byte) *identity.SecretKey {
	t.Helper()
	raw := make([]byte, 32)
	for i := range raw {
		raw[i] = seed + byte(i)
	}
	k, err := identity.ParseSecretKey([]byte(base64.StdEncoding.EncodeToString(raw)))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

var fixedNow = time.Date(2026, 2, 7, 15, 37, 8, 123_000_000, time.UTC)

// v3IsPrivateNetworkHost is v3's isPrivateNetworkHost: a check on the
// URL's text only (dashboard/server/alerts/notifications.ts).
func v3IsPrivateNetworkHost(host string) bool {
	h := strings.ToLower(host)
	if h == "localhost" || h == "0.0.0.0" || h == "::1" || strings.HasSuffix(h, ".local") || strings.HasSuffix(h, ".internal") {
		return true
	}
	for _, p := range []string{"127.", "10.", "192.168.", "169.254.", "fc", "fd"} {
		if strings.HasPrefix(h, p) {
			return true
		}
	}
	return false
}

// TestSSRFDNSRebindingBlocked: a host that resolved to a public address
// when the destination was saved and resolves to 127.0.0.1 when the
// notification is sent is refused at the connection. v3's text check
// passed it, and v3 then connected wherever the name led.
func TestSSRFDNSRebindingBlocked(t *testing.T) {
	recv := newHook(t, nil)
	res := newResolver()
	const host = "hooks.rebind.example.test"
	res.set(host, "203.0.113.10", "127.0.0.1")
	if v3IsPrivateNetworkHost(host) {
		t.Fatal("v3's text check refuses the host; the test needs one it passes")
	}
	c := &delivery.Channels{Guard: &delivery.Guard{Resolver: res}, Now: func() time.Time { return fixedNow }}
	set := delivery.Settings{Type: store.DestinationWebhook, URL: "https://" + host + ":" + recv.port() + "/hook/" + secretToken}
	if err := c.Check(context.Background(), set); err != nil {
		t.Fatalf("validation of the public answer: %v", err)
	}
	r := c.Post(context.Background(), set, delivery.TestNotification(), "")
	if r.Outcome != delivery.Permanent || !strings.Contains(r.Err.Error(), "private or reserved") {
		t.Fatalf("send after rebinding = %+v, want permanent and blocked", r)
	}
	if strings.Contains(r.Err.Error(), secretToken) {
		t.Fatalf("error shows the secret: %v", r.Err)
	}
	if n := recv.hits.Load(); n != 0 {
		t.Fatalf("receiver on 127.0.0.1 got %d requests", n)
	}
	// A literal private address is refused at save time as well.
	set.URL = "https://127.0.0.1:" + recv.port() + "/x"
	var ve *delivery.ValidationError
	if err := c.Check(context.Background(), set); !errors.As(err, &ve) || ve.Field != "webhookUrl" {
		t.Fatalf("check of a loopback URL = %v", err)
	}
}

// TestBlockedRanges: every range the guard refuses, and public addresses
// it lets through.
func TestBlockedRanges(t *testing.T) {
	for _, a := range []string{"127.0.0.1", "::1", "10.1.2.3", "172.16.0.1", "172.31.255.255", "192.168.1.1",
		"fc00::1", "fd12::1", "169.254.169.254", "fe80::1", "224.0.0.1", "ff02::1", "0.0.0.0", "::",
		"0.1.2.3", "100.64.0.1", "192.0.0.8", "198.18.0.1", "240.0.0.1", "255.255.255.255", "::ffff:127.0.0.1",
		"::ffff:10.0.0.1", "64:ff9b::a00:1", "64:ff9b:1::1"} {
		if !delivery.Blocked(netip.MustParseAddr(a)) {
			t.Errorf("%s is not blocked", a)
		}
	}
	for _, a := range []string{"203.0.113.10", "198.51.100.7", "8.8.8.8", "172.32.0.1", "2001:db8::1", "2606:4700::1"} {
		if delivery.Blocked(netip.MustParseAddr(a)) {
			t.Errorf("%s is blocked", a)
		}
	}
	if len(delivery.BlockedRanges()) < 19 {
		t.Fatalf("ranges = %v", delivery.BlockedRanges())
	}
}

// TestPrivateTargetsAllowedWhenConfigured: with
// ALERT_ALLOW_PRIVATE_WEBHOOKS=true a local receiver, even over http, gets
// the notification; without it the same receiver is refused.
func TestPrivateTargetsAllowedWhenConfigured(t *testing.T) {
	recv := newHook(t, nil)
	set := delivery.Settings{Type: store.DestinationWebhook, URL: recv.URL + "/hook"}
	off := &delivery.Channels{Guard: &delivery.Guard{}}
	if r := off.Post(context.Background(), set, delivery.TestNotification(), ""); r.Outcome != delivery.Permanent {
		t.Fatalf("http send without the setting = %+v", r)
	}
	https := delivery.Settings{Type: store.DestinationWebhook, URL: strings.Replace(recv.URL, "http://", "https://", 1) + "/hook"}
	if r := off.Post(context.Background(), https, delivery.TestNotification(), ""); r.Outcome != delivery.Permanent ||
		!strings.Contains(r.Err.Error(), "private or reserved") {
		t.Fatalf("https send to loopback without the setting = %+v", r)
	}
	on := &delivery.Channels{Guard: &delivery.Guard{AllowPrivate: true}}
	if r := on.Post(context.Background(), set, delivery.TestNotification(), ""); r.Outcome != delivery.Success || r.StatusCode != 204 {
		t.Fatalf("send with the setting = %+v", r)
	}
	if n := recv.hits.Load(); n != 1 {
		t.Fatalf("receiver got %d requests, want 1", n)
	}
}

// TestRedirectToPrivateBlocked: a receiver's redirect is never followed,
// so it can't lead a send to the cloud metadata address or anywhere else.
func TestRedirectToPrivateBlocked(t *testing.T) {
	target := newHook(t, nil)
	for _, loc := range []string{"http://169.254.169.254/latest/meta-data/", target.URL + "/after"} {
		hop := newHook(t, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, loc, http.StatusTemporaryRedirect)
		})
		c := &delivery.Channels{Guard: &delivery.Guard{AllowPrivate: true}}
		r := c.Post(context.Background(), delivery.Settings{Type: store.DestinationWebhook, URL: hop.URL + "/start"},
			delivery.TestNotification(), "")
		if r.Outcome != delivery.Permanent || r.StatusCode != http.StatusTemporaryRedirect ||
			!strings.Contains(r.Err.Error(), "redirects are not followed") {
			t.Fatalf("redirect to %s = %+v", loc, r)
		}
	}
	if n := target.hits.Load(); n != 0 {
		t.Fatalf("redirect target got %d requests", n)
	}
}

// TestOutcomeMapping: 2xx success; 408, 429, 5xx, timeouts and refused
// connections retryable; redirects and other 4xx permanent. Only a
// generic webhook carries the Idempotency-Key header.
func TestOutcomeMapping(t *testing.T) {
	cases := []struct {
		status int
		want   delivery.Outcome
	}{
		{200, delivery.Success}, {201, delivery.Success}, {204, delivery.Success},
		{301, delivery.Permanent}, {400, delivery.Permanent}, {401, delivery.Permanent}, {403, delivery.Permanent},
		{404, delivery.Permanent}, {410, delivery.Permanent}, {422, delivery.Permanent},
		{408, delivery.Retryable}, {429, delivery.Retryable}, {500, delivery.Retryable}, {502, delivery.Retryable},
		{503, delivery.Retryable}, {504, delivery.Retryable},
	}
	var status atomic.Int64
	recv := newHook(t, func(w http.ResponseWriter, r *http.Request) {
		if s := int(status.Load()); s >= 300 && s < 400 {
			w.Header().Set("Location", "/elsewhere")
		}
		w.WriteHeader(int(status.Load()))
		_, _ = w.Write([]byte("refused for " + r.URL.Path))
	})
	c := &delivery.Channels{Guard: &delivery.Guard{AllowPrivate: true}}
	set := delivery.Settings{Type: store.DestinationWebhook, URL: recv.URL + "/hook/" + secretToken}
	for _, tc := range cases {
		status.Store(int64(tc.status))
		r := c.Post(context.Background(), set, delivery.TestNotification(), "key-1")
		if r.Outcome != tc.want || r.StatusCode != tc.status {
			t.Errorf("status %d = %v (%d), want %v", tc.status, r.Outcome, r.StatusCode, tc.want)
		}
		if r.Err != nil && strings.Contains(r.Err.Error(), secretToken) {
			t.Errorf("status %d error shows the secret: %v", tc.status, r.Err)
		}
	}
	recv.mu.Lock()
	if got := recv.heads[0].Get("Idempotency-Key"); got != "key-1" {
		t.Errorf("Idempotency-Key = %q", got)
	}
	if got := recv.heads[0].Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q", got)
	}
	recv.mu.Unlock()

	// A Discord destination gets no Idempotency-Key.
	status.Store(204)
	disc := delivery.Settings{Type: store.DestinationDiscord, URL: recv.URL + "/discord"}
	if r := c.Post(context.Background(), disc, delivery.TestNotification(), "key-2"); r.Outcome != delivery.Success {
		t.Fatalf("discord = %+v", r)
	}
	recv.mu.Lock()
	if got := recv.heads[len(recv.heads)-1].Get("Idempotency-Key"); got != "" {
		t.Errorf("discord Idempotency-Key = %q", got)
	}
	recv.mu.Unlock()

	// A receiver that doesn't answer within the timeout is retryable.
	slow := newHook(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	})
	quick := &delivery.Channels{Guard: &delivery.Guard{AllowPrivate: true}, Timeout: 100 * time.Millisecond}
	r := quick.Post(context.Background(), delivery.Settings{Type: store.DestinationWebhook, URL: slow.URL + "/slow"},
		delivery.TestNotification(), "")
	if r.Outcome != delivery.Retryable || !errors.Is(r.Err, context.DeadlineExceeded) {
		t.Fatalf("timeout = %+v", r)
	}

	// A refused connection is retryable.
	closed := httptest.NewServer(http.NotFoundHandler())
	gone := closed.URL
	closed.Close()
	r = c.Post(context.Background(), delivery.Settings{Type: store.DestinationWebhook, URL: gone + "/gone"},
		delivery.TestNotification(), "")
	if r.Outcome != delivery.Retryable || r.StatusCode != 0 {
		t.Fatalf("refused connection = %+v", r)
	}
}

type golden struct {
	Message, RateMessage, Discord, Telegram, Webhook, TestWebhook string
}

func loadGolden(t *testing.T) golden {
	t.Helper()
	b, err := os.ReadFile("testdata/v3_payloads.json")
	if err != nil {
		t.Fatal(err)
	}
	var g golden
	if err := json.Unmarshal(b, &g); err != nil {
		t.Fatal(err)
	}
	return g
}

// goldenEvent is an alert event whose measures are the golden metrics.
func goldenEvent() string {
	return `{"ruleId":"rule-001","ruleName":"New-Deployment","triggerType":"threshold","agentId":"agt_1",
	"windowStart":"2026-02-07T03:32:07Z","windowEnd":"2026-02-07T15:37:07Z","complete":true,"hasData":true,"measures":[
	{"parameter":"request_count","value":12345,"threshold":null,"met":null},
	{"parameter":"error_rate","value":24.137931034482758,"threshold":5,"met":true},
	{"parameter":"parser_unknown_ratio","value":1.5,"threshold":null,"met":null},
	{"parameter":"response_time","value":406.23,"threshold":null,"met":null,"detail":{"average":406.23,"p95":1132.5,"p99":4205.76}},
	{"parameter":"top_hosts","value":null,"threshold":null,"met":null,"items":[{"key":"a.example.test","count":24},{"key":"b.example.test","count":1}]},
	{"parameter":"top_status_codes","value":null,"threshold":null,"met":null,"items":[{"key":"200","count":20},{"key":"503","count":4}]},
	{"parameter":"top_client_ips","value":null,"threshold":null,"met":null,"unavailable":"client_ips_not_stored"}]}`
}

func goldenNotification(t *testing.T) delivery.Notification {
	t.Helper()
	n, err := delivery.AlertNotification(goldenEvent(), "", "", "Default Agent")
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// TestBuildAlertMessageParity: the message is v3's buildAlertMessage, word
// for word, from the same metrics; v3's own unit test cases hold too.
func TestBuildAlertMessageParity(t *testing.T) {
	g := loadGolden(t)
	n := goldenNotification(t)
	if n.Message != g.Message {
		t.Fatalf("message\n got %q\nwant %q", n.Message, g.Message)
	}
	if n.Title != "🚨 New-Deployment" {
		t.Fatalf("title = %q", n.Title)
	}
	rate := delivery.MessageInput{RuleName: "New-Deployment", AgentName: "edge-01", TopIPLimit: 12,
		WindowEnd: time.Date(2026, 12, 23, 0, 5, 0, 0, time.UTC),
		Metrics: delivery.Object{{Key: "request_rate", Value: 0.5},
			{Key: "top_ips", Value: []any{delivery.Object{{Key: "ip", Value: "192.0.2.10"}, {Key: "count", Value: 1.0}}}}}}
	if got := delivery.BuildAlertMessage(rate); got != g.RateMessage {
		t.Fatalf("rate message\n got %q\nwant %q", got, g.RateMessage)
	}
	// notifications.test.ts, ported.
	ips := []any{
		delivery.Object{{Key: "ip", Value: "111.77.55.22"}, {Key: "count", Value: 24.0}},
		delivery.Object{{Key: "ip", Value: "204.76.203.25"}, {Key: "count", Value: 2.0}},
		delivery.Object{{Key: "ip", Value: "45.156.87.50"}, {Key: "count", Value: 1.0}},
	}
	msg := delivery.BuildAlertMessage(delivery.MessageInput{RuleName: "New-Deployment", AgentName: "Default Agent",
		TopIPLimit: 5, WindowEnd: time.Date(2026, 2, 7, 3, 37, 7, 0, time.UTC),
		Metrics: delivery.Object{{Key: "request_count", Value: 29.0}, {Key: "error_rate", Value: 24.14},
			{Key: "response_time", Value: delivery.Object{{Key: "average", Value: 406.23}, {Key: "p95", Value: 1132.01},
				{Key: "p99", Value: 4205.76}}}, {Key: "top_ips", Value: ips}}})
	for _, want := range []string{"Agent: Default Agent", "🚨 New-Deployment", "📈 Total Requests", "29", "❌ Error Rate",
		"24.14%", "⏱️ Response Time", "Avg: 406ms", "P95: 1132ms", "P99: 4206ms", "🔝 Top 3 IPs",
		"111.77.55.22 - 24 requests", "204.76.203.25 - 2 requests"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message lacks %q:\n%s", want, msg)
		}
	}
	if strings.Contains(msg, `[{"ip":`) {
		t.Errorf("message holds raw JSON:\n%s", msg)
	}
	client := delivery.BuildAlertMessage(delivery.MessageInput{RuleName: "r", AgentName: "Default Agent", TopIPLimit: 5,
		Metrics: delivery.Object{{Key: "top_client_ips", Value: []any{delivery.Object{{Key: "ip", Value: "10.10.10.10"}, {Key: "count", Value: 7.0}}}}}})
	if !strings.Contains(client, "🔝 Top 1 IPs") || !strings.Contains(client, "10.10.10.10 - 7 requests") {
		t.Errorf("top_client_ips message:\n%s", client)
	}
}

// TestDiscordPayloadParity: the Discord body is v3's byte for byte.
func TestDiscordPayloadParity(t *testing.T) {
	g := loadGolden(t)
	if got := string(delivery.Body(store.DestinationDiscord, goldenNotification(t), fixedNow)); got != g.Discord {
		t.Fatalf("discord\n got %s\nwant %s", got, g.Discord)
	}
}

// TestTelegramPayloadParity: the Telegram body is v3's byte for byte, and
// the chat goes in the sendMessage URL's query as v3's URLs carried it.
func TestTelegramPayloadParity(t *testing.T) {
	g := loadGolden(t)
	if got := string(delivery.Body(store.DestinationTelegram, goldenNotification(t), fixedNow)); got != g.Telegram {
		t.Fatalf("telegram\n got %s\nwant %s", got, g.Telegram)
	}
	recv := newHook(t, nil)
	const token = "123456789:" + secretToken
	c := &delivery.Channels{Guard: &delivery.Guard{AllowPrivate: true}, Now: func() time.Time { return fixedNow },
		Endpoint: func(u string) string { return strings.Replace(u, delivery.TelegramAPI, recv.URL, 1) }}
	r := c.Post(context.Background(), delivery.Settings{Type: store.DestinationTelegram, BotToken: token, ChatID: "-1001234567890"},
		goldenNotification(t), "key")
	if r.Outcome != delivery.Success {
		t.Fatalf("telegram send = %+v", r)
	}
	recv.mu.Lock()
	defer recv.mu.Unlock()
	if recv.paths[0] != "/bot"+token+"/sendMessage?chat_id=-1001234567890" || recv.bodies[0] != g.Telegram {
		t.Fatalf("telegram request = %s %s", recv.paths[0], recv.bodies[0])
	}
	if recv.heads[0].Get("Idempotency-Key") != "" {
		t.Fatal("telegram got an Idempotency-Key")
	}
}

// TestGenericWebhookPayloadParity: a generic webhook gets v3's title,
// message, timestamp and metadata, in v3's key order; the test message is
// v3's too.
func TestGenericWebhookPayloadParity(t *testing.T) {
	g := loadGolden(t)
	n := goldenNotification(t)
	if got := string(delivery.Body(store.DestinationWebhook, n, fixedNow)); got != g.Webhook {
		t.Fatalf("webhook\n got %s\nwant %s", got, g.Webhook)
	}
	if got := string(delivery.Body(store.DestinationWebhook, delivery.TestNotification(), fixedNow)); got != g.TestWebhook {
		t.Fatalf("test webhook\n got %s\nwant %s", got, g.TestWebhook)
	}
}

// TestSealedSecretsBound: a sealed secret opens only with its key, for
// its destination and type.
func TestSealedSecretsBound(t *testing.T) {
	k1, k2 := testKey(t, 1), testKey(t, 50)
	c := &delivery.Channels{Key: k1}
	set := delivery.Settings{Type: store.DestinationDiscord, URL: "https://discord.example.test/api/webhooks/1/" + secretToken}
	sealed, keyID, target, err := c.Seal("dst_a", set)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sealed, secretToken) || keyID != k1.ID() || target != "https://discord.example.test/…/****" {
		t.Fatalf("sealed = %q %q %q", sealed, keyID, target)
	}
	d := store.Destination{ID: "dst_a", Type: store.DestinationDiscord, URL: sealed, SecretKeyID: keyID}
	got, err := c.Open(d)
	if err != nil || got.URL != set.URL {
		t.Fatalf("open = %+v %v", got, err)
	}
	moved := d
	moved.ID = "dst_b"
	if _, err := c.Open(moved); err == nil {
		t.Fatal("a secret copied to another destination opened")
	}
	if _, err := (&delivery.Channels{Key: k2}).Open(d); !errors.Is(err, delivery.ErrOtherKey) {
		t.Fatalf("open under another key = %v", err)
	}
	if _, err := (&delivery.Channels{}).Open(d); !errors.Is(err, delivery.ErrNoKey) {
		t.Fatalf("open without a key = %v", err)
	}
	tg := delivery.Settings{Type: store.DestinationTelegram, BotToken: "123456789:" + secretToken, ChatID: "@alerts_room"}
	if tg.Display() != "https://api.telegram.org/bot****" || strings.Contains(tg.Display(), secretToken) {
		t.Fatalf("telegram target = %q", tg.Display())
	}
}

// TestSettingsValidation: what the API refuses before anything is sent.
func TestSettingsValidation(t *testing.T) {
	for _, tc := range []struct {
		name  string
		s     delivery.Settings
		field string
	}{
		{"http webhook", delivery.Settings{Type: "webhook", URL: "http://hooks.example.test/x"}, "webhookUrl"},
		{"user in URL", delivery.Settings{Type: "webhook", URL: "https://u:p@hooks.example.test/x"}, "webhookUrl"},
		{"no host", delivery.Settings{Type: "discord", URL: "https:///x"}, "webhookUrl"},
		{"missing URL", delivery.Settings{Type: "discord"}, "webhookUrl"},
		{"token on webhook", delivery.Settings{Type: "webhook", URL: "https://h.example.test/", BotToken: "1:abc"}, "botToken"},
		{"telegram URL", delivery.Settings{Type: "telegram", URL: "https://api.telegram.org/x"}, "webhookUrl"},
		{"bad token", delivery.Settings{Type: "telegram", BotToken: "123/../x", ChatID: "1"}, "botToken"},
		{"bad chat", delivery.Settings{Type: "telegram", BotToken: "123456:" + secretToken, ChatID: "1&x=2"}, "chatId"},
		{"unknown type", delivery.Settings{Type: "email", URL: "https://hooks.example.test/x"}, "type"},
		{"token on slack", delivery.Settings{Type: "slack", URL: "https://hooks.slack.example.test/x", BotToken: "1:abc"}, "botToken"},
	} {
		var ve *delivery.ValidationError
		if err := tc.s.Validate(); !errors.As(err, &ve) || ve.Field != tc.field {
			t.Errorf("%s: %v, want a %s error", tc.name, err, tc.field)
		}
	}
	ok := delivery.Settings{Type: "telegram", BotToken: "123456:" + secretToken, ChatID: "-1001234567890"}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
}
