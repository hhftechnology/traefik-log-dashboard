package delivery_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/delivery"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// The receivers below stand in for the targets users asked for (#139,
// discussions #178 and #182). Each takes the request shape its service
// documents and refuses anything else the way the service does; none of
// them is the real service.

// slackReceiver answers like a Slack incoming webhook: a JSON body with a
// non-empty text field gets 200 "ok"; anything else gets 400 "no_text".
func slackReceiver(t *testing.T) *hookServer {
	return newHook(t, func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			Text string `json:"text"`
		}
		if json.NewDecoder(r.Body).Decode(&b) != nil || b.Text == "" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte("no_text"))
			return
		}
		_, _ = w.Write([]byte("ok"))
	})
}

// appriseReceiver answers like the Apprise API's stateful endpoint
// POST /notify/{key}: a JSON body with a non-empty body field gets 200;
// anything else gets 400.
func appriseReceiver(t *testing.T) *hookServer {
	return newHook(t, func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			Body string `json:"body"`
		}
		if !strings.HasPrefix(r.URL.Path, "/notify/") || json.NewDecoder(r.Body).Decode(&b) != nil || b.Body == "" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte("Payload lacks minimum requirements."))
			return
		}
		w.WriteHeader(http.StatusOK)
	})
}

// ntfyReceiver answers like an ntfy topic URL: whatever is posted becomes
// the message text.
func ntfyReceiver(t *testing.T) *hookServer {
	return newHook(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"event":"message"}`))
	})
}

// TestRequestedTargetsBaseline records what the generic webhook alone does
// for each requested target: Slack and Apprise refuse its body, and ntfy
// takes it but shows the raw JSON as the message.
func TestRequestedTargetsBaseline(t *testing.T) {
	c := &delivery.Channels{Guard: &delivery.Guard{AllowPrivate: true}}
	n := delivery.TestNotification()

	slack := slackReceiver(t)
	r := c.Post(context.Background(), delivery.Settings{Type: store.DestinationWebhook, URL: slack.URL + "/services/T0/B0/" + secretToken}, n, "")
	if r.Outcome != delivery.Permanent || r.StatusCode != http.StatusBadRequest {
		t.Errorf("generic webhook to Slack = %+v, want refused with 400", r)
	}

	apprise := appriseReceiver(t)
	r = c.Post(context.Background(), delivery.Settings{Type: store.DestinationWebhook, URL: apprise.URL + "/notify/alerts"}, n, "")
	if r.Outcome != delivery.Permanent || r.StatusCode != http.StatusBadRequest {
		t.Errorf("generic webhook to Apprise = %+v, want refused with 400", r)
	}

	ntfy := ntfyReceiver(t)
	r = c.Post(context.Background(), delivery.Settings{Type: store.DestinationWebhook, URL: ntfy.URL + "/alerts"}, n, "")
	if r.Outcome != delivery.Success {
		t.Errorf("generic webhook to ntfy = %+v, want delivered", r)
	}
	ntfy.mu.Lock()
	defer ntfy.mu.Unlock()
	if !strings.HasPrefix(ntfy.bodies[0], `{"title":`) {
		t.Errorf("ntfy message = %q, want the raw JSON body", ntfy.bodies[0])
	}
}

// channelCase is one native channel the tests below run through.
type channelCase struct {
	typ  string
	recv func(*testing.T) *hookServer
	path string
}

var nativeChannels = []channelCase{
	{store.DestinationSlack, slackReceiver, "/services/T0/B0/" + secretToken},
	{store.DestinationApprise, appriseReceiver, "/notify/" + secretToken},
}

// TestSlackPayloadShape: Slack gets the title in bold and the message as
// mrkdwn text, with &, < and > escaped so nothing in a rule or agent name
// becomes a mention or a link, and link unfurling off.
func TestSlackPayloadShape(t *testing.T) {
	n := delivery.Notification{Title: "🚨 Edge <!channel> & co", Message: "Agent: a>b\nError Rate\n24.14%"}
	got := string(delivery.Body(store.DestinationSlack, n, fixedNow))
	want := `{"text":"*🚨 Edge &lt;!channel&gt; &amp; co*\nAgent: a&gt;b\nError Rate\n24.14%","unfurl_links":false,"unfurl_media":false}`
	if got != want {
		t.Fatalf("slack body\n got %s\nwant %s", got, want)
	}
	recv := slackReceiver(t)
	c := &delivery.Channels{Guard: &delivery.Guard{AllowPrivate: true}}
	r := c.Post(context.Background(), delivery.Settings{Type: store.DestinationSlack, URL: recv.URL + "/services/T0/B0/x"}, delivery.TestNotification(), "key-1")
	if r.Outcome != delivery.Success || r.StatusCode != http.StatusOK {
		t.Fatalf("send to the Slack receiver = %+v", r)
	}
	recv.mu.Lock()
	defer recv.mu.Unlock()
	if recv.heads[0].Get("Idempotency-Key") != "" {
		t.Error("Slack got an Idempotency-Key header")
	}
}

// TestApprisePayloadShape: Apprise gets title and body as plain text, of
// type warning.
func TestApprisePayloadShape(t *testing.T) {
	n := delivery.Notification{Title: "🚨 Edge", Message: "Agent: edge-01\n**not markdown**", Metadata: delivery.Object{{"ruleId", "r1"}}}
	got := string(delivery.Body(store.DestinationApprise, n, fixedNow))
	want := `{"title":"🚨 Edge","body":"Agent: edge-01\n**not markdown**","type":"warning","format":"text"}`
	if got != want {
		t.Fatalf("apprise body\n got %s\nwant %s", got, want)
	}
	recv := appriseReceiver(t)
	c := &delivery.Channels{Guard: &delivery.Guard{AllowPrivate: true}}
	r := c.Post(context.Background(), delivery.Settings{Type: store.DestinationApprise, URL: recv.URL + "/notify/alerts"}, delivery.TestNotification(), "")
	if r.Outcome != delivery.Success || r.StatusCode != http.StatusOK {
		t.Fatalf("send to the Apprise receiver = %+v", r)
	}
}

// TestAppriseURLValidation: an Apprise URL ends in the stateful endpoint
// /notify/<key>, behind any path prefix; the stateless endpoint, which
// needs the service URLs in the body, is refused.
func TestAppriseURLValidation(t *testing.T) {
	for _, u := range []string{"https://apprise.example.test/notify/alerts", "https://h.example.test/apprise/notify/team_ops-1/"} {
		if err := (delivery.Settings{Type: store.DestinationApprise, URL: u}).Validate(); err != nil {
			t.Errorf("%s: %v", u, err)
		}
	}
	for _, u := range []string{"https://apprise.example.test/notify", "https://apprise.example.test/notify/", "https://apprise.example.test/alerts",
		"https://apprise.example.test/notify/a/b", "https://apprise.example.test/notify/a%2Fb", "https://apprise.example.test/notify/alerts?x=1",
		"http://apprise.example.test/notify/alerts"} {
		var ve *delivery.ValidationError
		if err := (delivery.Settings{Type: store.DestinationApprise, URL: u}).Validate(); !errors.As(err, &ve) || ve.Field != "webhookUrl" {
			t.Errorf("%s: %v, want a webhookUrl error", u, err)
		}
	}
}

// TestNativeChannelSecretMasked: the URL of a Slack or Apprise destination
// is its secret. The display masks its path, a sealed copy doesn't hold
// it, and a refusal that quotes it shows it nowhere.
func TestNativeChannelSecretMasked(t *testing.T) {
	for _, tc := range nativeChannels {
		t.Run(tc.typ, func(t *testing.T) {
			recv := newHook(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte("refused " + r.URL.Path))
			})
			set := delivery.Settings{Type: tc.typ, URL: recv.URL + tc.path}
			if d := set.Display(); strings.Contains(d, secretToken) || !strings.HasSuffix(d, "/…/****") {
				t.Fatalf("display = %q", d)
			}
			c := &delivery.Channels{Guard: &delivery.Guard{AllowPrivate: true}, Key: testKey(t, 3)}
			sealed, _, target, err := c.Seal("dst_x", set)
			if err != nil || strings.Contains(sealed, secretToken) || strings.Contains(target, secretToken) {
				t.Fatalf("seal = %q %q %v", sealed, target, err)
			}
			got, err := c.Open(store.Destination{ID: "dst_x", Type: tc.typ, URL: sealed, SecretKeyID: c.Key.ID()})
			if err != nil || got.URL != set.URL {
				t.Fatalf("open = %+v %v", got, err)
			}
			r := c.Post(context.Background(), set, delivery.TestNotification(), "")
			if r.Outcome != delivery.Permanent || r.Err == nil || strings.Contains(r.Err.Error(), secretToken) {
				t.Fatalf("refused send = %+v", r)
			}
		})
	}
}

// TestNativeChannelGuardApplied: Slack and Apprise sends go through the
// same guard as every other channel: a host that resolves to loopback is
// refused at save time and at the connection, and no request is made.
func TestNativeChannelGuardApplied(t *testing.T) {
	for _, tc := range nativeChannels {
		t.Run(tc.typ, func(t *testing.T) {
			recv := tc.recv(t)
			res := newResolver()
			const host = "hooks.rebind.example.test"
			res.set(host, "203.0.113.10", "127.0.0.1")
			c := &delivery.Channels{Guard: &delivery.Guard{Resolver: res}}
			set := delivery.Settings{Type: tc.typ, URL: "https://" + host + ":" + recv.port() + tc.path}
			if err := c.Check(context.Background(), set); err != nil {
				t.Fatalf("check of the public answer: %v", err)
			}
			r := c.Post(context.Background(), set, delivery.TestNotification(), "")
			if r.Outcome != delivery.Permanent || !strings.Contains(r.Err.Error(), "private or reserved") {
				t.Fatalf("send after rebinding = %+v", r)
			}
			set.URL = "https://127.0.0.1:" + recv.port() + tc.path
			var ve *delivery.ValidationError
			if err := c.Check(context.Background(), set); !errors.As(err, &ve) || ve.Field != "webhookUrl" {
				t.Fatalf("check of a loopback URL = %v", err)
			}
			if n := recv.hits.Load(); n != 0 {
				t.Fatalf("receiver got %d requests", n)
			}
		})
	}
}

// TestNativeChannelOutcomeMapping: Slack and Apprise answers map like
// every channel's. Apprise's 424, some services failed, is permanent: a
// second send would repeat the message to the services that took it.
func TestNativeChannelOutcomeMapping(t *testing.T) {
	cases := []struct {
		status int
		want   delivery.Outcome
	}{
		{200, delivery.Success}, {204, delivery.Success}, {302, delivery.Permanent}, {400, delivery.Permanent},
		{403, delivery.Permanent}, {404, delivery.Permanent}, {410, delivery.Permanent}, {424, delivery.Permanent},
		{429, delivery.Retryable}, {500, delivery.Retryable}, {503, delivery.Retryable},
	}
	for _, tc := range nativeChannels {
		t.Run(tc.typ, func(t *testing.T) {
			var status atomic.Int64
			recv := newHook(t, func(w http.ResponseWriter, _ *http.Request) {
				if s := int(status.Load()); s >= 300 && s < 400 {
					w.Header().Set("Location", "/elsewhere")
				}
				w.WriteHeader(int(status.Load()))
			})
			c := &delivery.Channels{Guard: &delivery.Guard{AllowPrivate: true}}
			set := delivery.Settings{Type: tc.typ, URL: recv.URL + tc.path}
			for _, cs := range cases {
				status.Store(int64(cs.status))
				if r := c.Post(context.Background(), set, delivery.TestNotification(), ""); r.Outcome != cs.want || r.StatusCode != cs.status {
					t.Errorf("status %d = %v (%d), want %v", cs.status, r.Outcome, r.StatusCode, cs.want)
				}
			}
			if _, ok := c.Senders()[tc.typ]; !ok {
				t.Errorf("no outbox sender for %s", tc.typ)
			}
		})
	}
}
