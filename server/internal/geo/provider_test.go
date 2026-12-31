package geo_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/geo"
)

// Remote provider tests. Every answer comes from a local httptest server
// that serves the recorded synthetic fixtures in testdata/providers; no
// test ever calls a real provider. Addresses are from documentation ranges
// (203.0.113.0/24, 2001:db8::/32).

// fakeClock is a settable clock for the cooldown.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now }

func (c *fakeClock) Add(d time.Duration) { c.mu.Lock(); c.now = c.now.Add(d); c.mu.Unlock() }

func newClock() *fakeClock { return &fakeClock{now: time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)} }

// reply is one scripted answer of a stub provider.
type reply struct {
	status  int
	fixture string // file in testdata/providers
	body    string // used when fixture is ""
}

// stub is a stand-in provider: it plays its script in order, repeating
// the last reply, and records every request it gets.
type stub struct {
	srv      *httptest.Server
	mu       sync.Mutex
	script   []reply
	requests []*http.Request
	count    atomic.Int64
}

func newStub(t *testing.T, script ...reply) *stub {
	t.Helper()
	s := &stub{script: script}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		n := int(s.count.Add(1))
		s.requests = append(s.requests, r.Clone(context.Background()))
		rep := s.script[min(n, len(s.script))-1]
		s.mu.Unlock()
		body := []byte(rep.body)
		if rep.fixture != "" {
			b, err := os.ReadFile(filepath.Join("testdata", "providers", rep.fixture))
			if err != nil {
				t.Errorf("fixture %s: %v", rep.fixture, err)
			}
			body = b
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(cmpOr(rep.status, http.StatusOK))
		_, _ = w.Write(body)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *stub) setScript(script ...reply) {
	s.mu.Lock()
	s.script = script
	s.count.Store(0)
	s.mu.Unlock()
}

func cmpOr(a, b int) int {
	if a != 0 {
		return a
	}
	return b
}

func provider(t *testing.T, kind geo.Kind, base, key string) geo.Provider {
	t.Helper()
	p, err := geo.NewProvider(geo.Spec{Kind: kind, BaseURL: base, Key: key}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func chain(clock *fakeClock, log *slog.Logger, ps ...geo.Provider) *geo.Chain {
	return geo.NewChain(geo.ChainOptions{Providers: ps, Timeout: 2 * time.Second, Concurrency: 4, Now: clock.Now, Logger: log})
}

var (
	publicV4 = netip.MustParseAddr("203.0.113.7")
	publicV6 = netip.MustParseAddr("2001:db8::7")
)

// TestProviderCooldownStopsRetries: after two failures in a row (429,
// then 500) the provider is left alone until the cooldown passes; then
// it is asked again, a malformed body starts a new cooldown, and a good
// answer clears it.
func TestProviderCooldownStopsRetries(t *testing.T) {
	s := newStub(t, reply{status: 429}, reply{status: 500}, reply{body: "{not json"})
	clock := newClock()
	c := chain(clock, nil, provider(t, geo.KindIPWhoIs, s.srv.URL, ""))
	ctx := context.Background()
	var httpErr *geo.HTTPError
	if _, found, err := c.Lookup(ctx, publicV4); found || !errors.As(err, &httpErr) || httpErr.Status != 429 {
		t.Fatalf("first lookup = %v %v, want HTTP 429", found, err)
	}
	if _, _, err := c.Lookup(ctx, publicV4); !errors.As(err, &httpErr) || httpErr.Status != 500 {
		t.Fatalf("second lookup = %v, want HTTP 500", err)
	}
	for range 20 {
		if _, found, _ := c.Lookup(ctx, publicV4); found {
			t.Fatal("found during the cooldown")
		}
	}
	if n := s.count.Load(); n != 2 {
		t.Fatalf("requests during the cooldown = %d, want 2", n)
	}
	if st := c.Status()[0]; !st.CoolingDown || st.Failures != 2 || st.ConsecutiveFailures != 2 {
		t.Fatalf("status in cooldown = %+v", st)
	}
	clock.Add(geo.ProviderCooldown + time.Second)
	if _, _, err := c.Lookup(ctx, publicV4); err == nil || s.count.Load() != 3 {
		t.Fatalf("after the cooldown = %v with %d requests, want a malformed-body error on request 3", err, s.count.Load())
	}
	_, _, _ = c.Lookup(ctx, publicV4)
	if n := s.count.Load(); n != 3 {
		t.Fatalf("a failure after the cooldown must start a new one: %d requests", n)
	}
	s.setScript(reply{fixture: "ipwhois-ipv4.json"})
	clock.Add(geo.ProviderCooldown + time.Second)
	if loc, found, err := c.Lookup(ctx, publicV4); !found || err != nil || loc.CountryCode != "NL" {
		t.Fatalf("recovered lookup = %+v %v %v", loc, found, err)
	}
	if st := c.Status()[0]; st.CoolingDown || st.ConsecutiveFailures != 0 || st.Successes != 1 || st.LastError != "" {
		t.Fatalf("status after recovery = %+v", st)
	}
}

// TestLocalHitSkipsProviders: an address the local file knows never
// reaches a provider; one it does not know does.
func TestLocalHitSkipsProviders(t *testing.T) {
	s := newStub(t, reply{fixture: "ipwhois-ipv4.json"})
	path := writeFixture(t, t.TempDir(), "city.mmdb", "GeoLite2-City", cityFixture()...)
	r := geo.New(geo.Options{Path: path, Remote: chain(newClock(), nil, provider(t, geo.KindIPWhoIs, s.srv.URL, ""))})
	if loc, src, err := r.Lookup(context.Background(), netip.MustParseAddr("192.0.2.1")); src != geo.SourceLocal || err != nil || loc.CountryCode != "DE" {
		t.Fatalf("local = %+v %q %v", loc, src, err)
	}
	if n := s.count.Load(); n != 0 {
		t.Fatalf("a local hit made %d provider requests", n)
	}
	if loc, src, _ := r.Lookup(context.Background(), publicV4); src != geo.SourceRemote || loc.CountryCode != "NL" || s.count.Load() != 1 {
		t.Fatalf("remote = %+v %q, %d requests", loc, src, s.count.Load())
	}
}

// failTransport fails the test on any request.
type failTransport struct{ t *testing.T }

func (f failTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	f.t.Errorf("unexpected outbound request to %s", r.URL.Host)
	return nil, errors.New("no network in this test")
}

// TestNoProviderMeansNoOutboundRequest: with no provider configured,
// nothing is sent anywhere, whatever is looked up.
func TestNoProviderMeansNoOutboundRequest(t *testing.T) {
	client := &http.Client{Transport: failTransport{t}}
	ps, err := geo.NewProviders(nil, client)
	if err != nil || len(ps) != 0 {
		t.Fatalf("NewProviders(nil) = %v %v", ps, err)
	}
	r := geo.New(geo.Options{Remote: geo.NewChain(geo.ChainOptions{Providers: ps})})
	for a, want := range map[string]geo.Source{"203.0.113.7": geo.SourceNone, "2001:db8::7": geo.SourceNone, "10.0.0.1": geo.SourcePrivate} {
		if _, src, err := r.Lookup(context.Background(), netip.MustParseAddr(a)); src != want || err != nil {
			t.Fatalf("%s = %q %v, want %q", a, src, err, want)
		}
	}
	if st := r.Status(); len(st.Providers) != 0 {
		t.Fatalf("status lists providers: %+v", st.Providers)
	}
}

// TestPrivateAddressNeverSent: private, loopback and link-local addresses
// never reach a provider, through the resolver or the chain itself.
func TestPrivateAddressNeverSent(t *testing.T) {
	s := newStub(t, reply{fixture: "ipwhois-ipv4.json"})
	c := chain(newClock(), nil, provider(t, geo.KindIPWhoIs, s.srv.URL, ""))
	r := geo.New(geo.Options{Remote: c})
	for _, a := range []string{"10.1.2.3", "192.168.1.1", "127.0.0.1", "fe80::1", "fd00::1", "::ffff:10.0.0.1"} {
		ip := netip.MustParseAddr(a)
		_, _, _ = r.Lookup(context.Background(), ip)
		_, _, _ = c.Lookup(context.Background(), ip)
	}
	if n := s.count.Load(); n != 0 {
		t.Fatalf("private addresses made %d requests", n)
	}
}

// TestProviderAnswers reads every recorded fixture through its adapter.
// A field the answer lacks stays empty: no city or coordinates are made up.
func TestProviderAnswers(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	for _, tc := range []struct {
		name    string
		kind    geo.Kind
		rep     reply
		ip      netip.Addr
		want    geo.Location
		found   bool
		wantErr bool
	}{
		{"ipwhois IPv4", geo.KindIPWhoIs, reply{fixture: "ipwhois-ipv4.json"}, publicV4, geo.Location{CountryCode: "NL", City: "Amsterdam", Latitude: f(52.3676), Longitude: f(4.9041)}, true, false},
		{"ipwhois IPv6", geo.KindIPWhoIs, reply{fixture: "ipwhois-ipv6.json"}, publicV6, geo.Location{CountryCode: "JP", City: "Tokyo", Latitude: f(35.6762), Longitude: f(139.6503)}, true, false},
		{"ipwhois fail", geo.KindIPWhoIs, reply{fixture: "ipwhois-fail.json"}, publicV4, geo.Location{}, false, false},
		{"ipwhois no coordinates", geo.KindIPWhoIs, reply{fixture: "ipwhois-no-coordinates.json"}, publicV4, geo.Location{CountryCode: "KE"}, true, false},
		{"ipwhois unknown country", geo.KindIPWhoIs, reply{fixture: "ipwhois-unknown-country.json"}, publicV4, geo.Location{}, false, false},
		{"ip-api shape", geo.KindIPWhoIs, reply{fixture: "ipapi-shape.json"}, publicV4, geo.Location{CountryCode: "BR", City: "Recife", Latitude: f(-8.05), Longitude: f(-34.9)}, true, false},
		{"internetdata country only", geo.KindInternetData, reply{fixture: "internetdata-country-only.json"}, publicV4, geo.Location{CountryCode: "US"}, true, false},
		{"internetdata city", geo.KindInternetData, reply{fixture: "internetdata-city.json"}, publicV4, geo.Location{CountryCode: "US", City: "Mountain View", Latitude: f(37.386), Longitude: f(-122.0838)}, true, false},
		{"internetdata bogon", geo.KindInternetData, reply{fixture: "internetdata-bogon.json"}, publicV4, geo.Location{}, false, false},
		{"ip2location", geo.KindIP2Location, reply{fixture: "ip2location-ipv4.json"}, publicV4, geo.Location{CountryCode: "DE", City: "Berlin", Latitude: f(52.52437), Longitude: f(13.41053)}, true, false},
		{"ip2location unknown", geo.KindIP2Location, reply{fixture: "ip2location-unknown.json"}, publicV4, geo.Location{}, false, false},
		{"ip2location error body", geo.KindIP2Location, reply{status: 401, fixture: "ip2location-error.json"}, publicV4, geo.Location{}, false, true},
		{"malformed JSON", geo.KindIPWhoIs, reply{body: `{"country_code":`}, publicV4, geo.Location{}, false, true},
		{"403", geo.KindInternetData, reply{status: 403}, publicV4, geo.Location{}, false, true},
		{"5xx", geo.KindIP2Location, reply{status: 503}, publicV4, geo.Location{}, false, true},
		{"redirect not followed", geo.KindIPWhoIs, reply{status: 302}, publicV4, geo.Location{}, false, true},
		{"body over the limit", geo.KindIPWhoIs, reply{body: `{"country_code":"NL","city":"` + strings.Repeat("x", geo.MaxResponseBytes) + `"}`}, publicV4, geo.Location{}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newStub(t, tc.rep)
			loc, found, err := provider(t, tc.kind, s.srv.URL, "").Lookup(context.Background(), tc.ip)
			if found != tc.found || (err != nil) != tc.wantErr || show(loc) != show(tc.want) {
				t.Fatalf("= %v %v %v, want %v %v err=%v", show(loc), found, err, show(tc.want), tc.found, tc.wantErr)
			}
			if n := s.count.Load(); n != 1 {
				t.Fatalf("%d requests, want exactly 1 (no retries)", n)
			}
		})
	}
}

func show(l geo.Location) string {
	s := fmt.Sprintf("{%s %q", l.CountryCode, l.City)
	if l.Latitude != nil || l.Longitude != nil {
		s += fmt.Sprintf(" %v,%v", deref(l.Latitude), deref(l.Longitude))
	}
	return s + "}"
}

func deref(p *float64) any {
	if p == nil {
		return nil
	}
	return *p
}

// TestProviderTimeout: a provider slower than the timeout fails the
// lookup in time and counts as a failure.
func TestProviderTimeout(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })
	c := geo.NewChain(geo.ChainOptions{Providers: []geo.Provider{provider(t, geo.KindIPWhoIs, srv.URL, "")}, Timeout: 100 * time.Millisecond})
	start := time.Now()
	if _, found, err := c.Lookup(context.Background(), publicV4); found || err == nil {
		t.Fatalf("= %v %v, want a timeout", found, err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("took %s", d)
	}
	if st := c.Status()[0]; st.Failures != 1 {
		t.Fatalf("status = %+v", st)
	}
}

// TestFailoverToNextProvider: a failing or unknowing provider passes the
// address to the next one in the configured order.
func TestFailoverToNextProvider(t *testing.T) {
	down := newStub(t, reply{status: 503})
	blank := newStub(t, reply{fixture: "internetdata-bogon.json"})
	up := newStub(t, reply{fixture: "ip2location-ipv4.json"})
	c := chain(newClock(), nil,
		provider(t, geo.KindIPWhoIs, down.srv.URL, ""),
		provider(t, geo.KindInternetData, blank.srv.URL, ""),
		provider(t, geo.KindIP2Location, up.srv.URL, ""))
	loc, found, err := c.Lookup(context.Background(), publicV4)
	if !found || err != nil || loc.CountryCode != "DE" {
		t.Fatalf("= %+v %v %v", loc, found, err)
	}
	if down.count.Load() != 1 || blank.count.Load() != 1 || up.count.Load() != 1 {
		t.Fatalf("requests = %d %d %d", down.count.Load(), blank.count.Load(), up.count.Load())
	}
}

// TestAllProvidersInCooldownReturnsFast: once every provider rests, a
// lookup answers unknown at once and sends nothing.
func TestAllProvidersInCooldownReturnsFast(t *testing.T) {
	a, b := newStub(t, reply{status: 429}), newStub(t, reply{status: 500})
	c := chain(newClock(), nil, provider(t, geo.KindIPWhoIs, a.srv.URL, ""), provider(t, geo.KindInternetData, b.srv.URL, ""))
	_, _, _ = c.Lookup(context.Background(), publicV4)
	_, _, _ = c.Lookup(context.Background(), publicV4)
	start := time.Now()
	for range 100 {
		if _, found, _ := c.Lookup(context.Background(), publicV4); found {
			t.Fatal("found")
		}
	}
	if d := time.Since(start); d > 200*time.Millisecond || a.count.Load()+b.count.Load() != 4 {
		t.Fatalf("100 lookups took %s with %d requests", d, a.count.Load()+b.count.Load())
	}
}

// TestIP2LocationKeyNeverShown: the key is sent only in keyed mode and
// never appears in logs, status or errors, even when the provider echoes
// it back.
func TestIP2LocationKeyNeverShown(t *testing.T) {
	const canary = "tld-test-canary-0001" // stands in for an API key
	s := newStub(t, reply{status: 401, body: `{"error":{"error_code":10001,"error_message":"Invalid key ` + canary + `"}}`},
		reply{status: 500, body: canary}, reply{status: 200, body: canary})
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	clock := newClock()
	c := chain(clock, log, provider(t, geo.KindIP2Location, s.srv.URL, canary))
	var out []string
	for range 3 {
		_, _, err := c.Lookup(context.Background(), publicV4)
		out = append(out, fmt.Sprint(err), fmt.Sprintf("%+v", err))
		clock.Add(geo.ProviderCooldown + time.Second)
	}
	out = append(out, fmt.Sprintf("%+v %#v", c.Status(), c.Status()), logs.String())
	for _, o := range out {
		if strings.Contains(o, canary) {
			t.Fatalf("the key leaked: %s", o)
		}
	}
	if s.count.Load() != 3 || s.requests[0].URL.Query().Get("key") != canary || s.requests[0].URL.Query().Get("ip") != publicV4.String() {
		t.Fatalf("keyed requests = %d %v", s.count.Load(), s.requests[0].URL.Query().Has("key"))
	}
	// Keyless mode sends no key parameter at all.
	free := newStub(t, reply{fixture: "ip2location-ipv4.json"})
	_, _, _ = provider(t, geo.KindIP2Location, free.srv.URL, "").Lookup(context.Background(), publicV4)
	if q := free.requests[0].URL.Query(); q.Has("key") {
		t.Fatalf("keyless request sent a key: %v", q)
	}
}

// TestLookupAllBoundsRemoteWork: a batch asks providers for at most
// MaxRemoteLookups addresses, with at most Concurrency requests at once.
func TestLookupAllBoundsRemoteWork(t *testing.T) {
	var inFlight, peak atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := inFlight.Add(1)
		for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
		}
		time.Sleep(20 * time.Millisecond)
		inFlight.Add(-1)
		_, _ = w.Write([]byte(`{"success":true,"country_code":"NL"}`))
	}))
	t.Cleanup(srv.Close)
	c := geo.NewChain(geo.ChainOptions{Providers: []geo.Provider{provider(t, geo.KindIPWhoIs, srv.URL, "")}, Concurrency: 2})
	r := geo.New(geo.Options{Remote: c, MaxRemoteLookups: 5, Workers: 8})
	var ips []netip.Addr
	for i := range 9 {
		ips = append(ips, netip.AddrFrom4([4]byte{203, 0, 113, byte(20 + i)}))
	}
	ips = append(ips, netip.MustParseAddr("10.0.0.1"))
	got := r.LookupAll(context.Background(), ips)
	if len(got) != len(ips) {
		t.Fatalf("%d answers for %d addresses", len(got), len(ips))
	}
	for i, a := range got {
		if want := i < 5; (a.Source == geo.SourceRemote) != want || (want && a.Location.CountryCode != "NL") {
			t.Errorf("address %d = %+v", i, a)
		}
	}
	if peak.Load() > 2 {
		t.Fatalf("peak concurrency = %d, want at most 2", peak.Load())
	}
}

// TestNewProviderRefusesBadSpecs: unknown kinds and odd addresses never
// become a provider.
func TestNewProviderRefusesBadSpecs(t *testing.T) {
	for _, s := range []geo.Spec{
		{Kind: "maxmind-web", BaseURL: "https://example.net"},
		{Kind: geo.KindIPWhoIs, BaseURL: "ftp://example.net"},
		{Kind: geo.KindIPWhoIs, BaseURL: "https://user:pass@example.net"},
		{Kind: geo.KindIPWhoIs, BaseURL: "https://example.net/?q=1"},
		{Kind: geo.KindIPWhoIs, BaseURL: "https://"},
	} {
		if _, err := geo.NewProvider(s, nil); err == nil {
			t.Errorf("%+v: no error", s)
		}
	}
}
