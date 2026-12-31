package delivery_test

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/delivery"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// TestPayloadMatchesJavaScript checks the JSON writer against what v3's
// JSON.stringify gives for the same values.
func TestPayloadMatchesJavaScript(t *testing.T) {
	o := delivery.Object{
		{Key: "text", Value: "a\"b\\c\b\f\n\r\t\x01<é>"},
		{Key: "none", Value: nil},
		{Key: "yes", Value: true},
		{Key: "int", Value: 7},
		{Key: "int64", Value: int64(8)},
		{Key: "zero", Value: 0.0},
		{Key: "nan", Value: math.NaN()},
		{Key: "big", Value: 1e21},
		{Key: "small", Value: 1.5e-7},
		{Key: "list", Value: []any{1.5, "x"}},
		{Key: "other", Value: map[string]int{"n": 1}},
		{Key: "unwritable", Value: func() {}},
	}
	b, err := o.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	want := `{"text":"a\"b\\c\b\f\n\r\t\u0001<é>","none":null,"yes":true,"int":7,"int64":8,"zero":0,"nan":null,` +
		`"big":1e+21,"small":1.5e-7,"list":[1.5,"x"],"other":{"n":1},"unwritable":null}`
	if string(b) != want {
		t.Errorf("payload = %s\nwant      %s", b, want)
	}
	if !json.Valid(b) {
		t.Error("the payload is not JSON")
	}
}

func TestAlertMessageOtherMetrics(t *testing.T) {
	ips := []any{}
	for i := range 7 {
		ips = append(ips, delivery.Object{{Key: "ip", Value: netip.AddrFrom4([4]byte{192, 0, 2, byte(i)}).String()}, {Key: "count", Value: 1.0}})
	}
	got := delivery.BuildAlertMessage(delivery.MessageInput{RuleName: "Synthetic", AgentName: "Edge", Metrics: delivery.Object{
		{Key: "request_count", Value: -1234567.0},
		{Key: "parser_error_ratio", Value: 1.5},
		{Key: "top_ips", Value: ips},
		{Key: "queue_depth", Value: 12.0},
		{Key: "note", Value: "busy"},
		{Key: "flag", Value: true},
		{Key: "unset", Value: nil},
	}})
	for _, want := range []string{"-1,234,567", "Parser Error Ratio\n1.50%", "Top 5 IPs", "192.0.2.4 - 1 request\n",
		"queue_depth: 12", "note: busy", "flag: true"} {
		if !strings.Contains(got, want) {
			t.Errorf("the message lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "192.0.2.5") || strings.Contains(got, "unset") {
		t.Errorf("the message shows too much:\n%s", got)
	}
	if _, err := delivery.AlertNotification("{", "r", "a1", ""); err == nil {
		t.Error("an unreadable event made a notification")
	}
	if b := string(delivery.Body(store.DestinationWebhook, delivery.Notification{Title: "t"}, time.Time{})); !strings.Contains(b, `"metadata":{}`) {
		t.Errorf("body without metadata = %s", b)
	}
}

func TestSettingsEdges(t *testing.T) {
	err := delivery.Settings{Type: store.DestinationSlack, URL: "https://hooks.example.com/x", ChatID: "1"}.Validate()
	var ve *delivery.ValidationError
	if !errors.As(err, &ve) || ve.Field != "chatId" || !strings.HasPrefix(err.Error(), "chatId: ") {
		t.Errorf("a chat ID for Slack = %v", err)
	}
	if got := (delivery.Settings{Type: store.DestinationSlack, URL: "://"}).Display(); got != "" {
		t.Errorf("display of an unreadable URL = %q", got)
	}
	if got := delivery.Redact(errors.New(strings.Repeat("word ", 1000))); len(got) >= 5000 {
		t.Errorf("a stored error is %d characters", len(got))
	}
	for o, want := range map[delivery.Outcome]string{delivery.Success: store.AttemptSuccess,
		delivery.Retryable: store.AttemptRetryable, delivery.Permanent: store.AttemptPermanent} {
		if o.String() != want {
			t.Errorf("outcome %d = %q, want %q", o, o, want)
		}
	}
}

// failingResolver answers every lookup with err and no address.
type failingResolver struct{ err error }

func (r failingResolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return nil, r.err
}

// TestDialErrorsNameNoResolver checks that a failed lookup says why, not
// which DNS server answered.
func TestDialErrorsNameNoResolver(t *testing.T) {
	ctx := context.Background()
	const server = "192.0.2.53:53"
	for want, err := range map[string]error{
		"no such host":     &net.DNSError{Server: server, IsNotFound: true},
		"lookup timed out": &net.DNSError{Server: server, IsTimeout: true},
		"lookup failed":    &net.DNSError{Server: server},
		"synthetic":        errors.New("synthetic"),
		"has no address":   nil,
	} {
		g := &delivery.Guard{Resolver: failingResolver{err}}
		_, got := g.DialContext(ctx, "tcp", "hooks.example.com:443")
		if got == nil || !strings.Contains(got.Error(), want) || strings.Contains(got.Error(), server) {
			t.Errorf("dial = %v, want %q", got, want)
		}
	}
	g := &delivery.Guard{}
	for _, addr := range []string{"no-port", "192.0.2.1:synthetic-port"} {
		if _, err := g.DialContext(ctx, "tcp", addr); err == nil {
			t.Errorf("dial %q succeeded", addr)
		}
	}
	r := newResolver()
	r.answers["inside.example.com"] = [][]netip.Addr{{netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("10.0.0.1")}}
	if err := (&delivery.Guard{Resolver: r}).Check(ctx, "inside.example.com"); !errors.Is(err, delivery.ErrBlockedAddress) {
		t.Errorf("a host with only private addresses = %v", err)
	}
}
