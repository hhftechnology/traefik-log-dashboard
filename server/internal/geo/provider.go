package geo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A Provider is a remote GeoIP service. It is asked once per lookup and
// never retries. found is false when it does not know the address; err
// is set when it could not answer, and is an *HTTPError when it answered
// with an error status. Neither ever holds the request URL or a key.
type Provider interface {
	Name() string
	Lookup(ctx context.Context, ip netip.Addr) (loc Location, found bool, err error)
}

// HTTPError is a provider's answer with a status other than 2xx.
type HTTPError struct {
	Provider string
	Status   int
}

func (e *HTTPError) Error() string { return e.Provider + ": HTTP " + strconv.Itoa(e.Status) }

// Kind names a provider adapter.
type Kind string

// Provider adapters. None is used unless it is configured.
const (
	KindIPWhoIs      Kind = "ipwhois"      // ipwho.is and ip-api style answers (v3's default)
	KindInternetData Kind = "internetdata" // api.internetdata.io (adapted from PR #236)
	KindIP2Location  Kind = "ip2location"  // api.ip2location.io, keyless or keyed (#237)
)

// DefaultBaseURL is each adapter's service address when none is set.
var DefaultBaseURL = map[Kind]string{
	KindIPWhoIs:      "https://ipwho.is",
	KindInternetData: "https://api.internetdata.io",
	KindIP2Location:  "https://api.ip2location.io",
}

// Spec configures one provider.
type Spec struct {
	Kind Kind
	// BaseURL is the service address; "" means DefaultBaseURL[Kind].
	BaseURL string
	// Key is IP2Location's API key; "" is its keyless mode. Other kinds
	// take none.
	Key string
}

// Limits on remote lookups.
const (
	// MaxResponseBytes caps a provider's answer; a longer one is an error.
	MaxResponseBytes = 64 << 10
	// ProviderFailureThreshold failures in a row start a cooldown when the
	// last was a 403, a 429, a 5xx, a timeout, a network error or a bad body.
	ProviderFailureThreshold = 2
	// ProviderCooldown is how long a provider is left alone.
	ProviderCooldown = 5 * time.Minute
	// DefaultLookupTimeout bounds one request (v3 GEOIP_LOOKUP_TIMEOUT_MS).
	DefaultLookupTimeout = 3500 * time.Millisecond
	// DefaultConcurrency bounds requests in flight across all providers
	// (v3 GEOIP_LOOKUP_CONCURRENCY).
	DefaultConcurrency = 10
)

const userAgent = "traefik-log-dashboard/4 (+https://github.com/hhftechnology/traefik-log-dashboard)"

// NewClient returns the HTTP client providers share: it follows no
// redirect, so an answer always comes from the configured host.
func NewClient() *http.Client {
	return &http.Client{
		Transport:     http.DefaultTransport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// NewProviders builds providers in the order given; client nil means
// NewClient. No request is sent.
func NewProviders(specs []Spec, client *http.Client) ([]Provider, error) {
	ps := make([]Provider, 0, len(specs))
	for _, s := range specs {
		p, err := NewProvider(s, client)
		if err != nil {
			return nil, err
		}
		ps = append(ps, p)
	}
	return ps, nil
}

// NewProvider builds one provider. The base URL must be http or https,
// with a host and no user info, query or fragment.
func NewProvider(s Spec, client *http.Client) (Provider, error) {
	def, ok := DefaultBaseURL[s.Kind]
	if !ok {
		return nil, fmt.Errorf("unknown GeoIP provider %q: want ipwhois, internetdata or ip2location", s.Kind)
	}
	base, err := ParseBaseURL(cmpOr(s.BaseURL, def))
	if err != nil {
		return nil, fmt.Errorf("GeoIP provider %s: %w", s.Kind, err)
	}
	if client == nil {
		client = NewClient()
	}
	name := string(s.Kind)
	if d, _ := ParseBaseURL(def); base.String() != d.String() {
		name += "@" + base.Host // tells two addresses of one kind apart
	}
	h := httpProvider{name: name, base: base, client: client}
	switch s.Kind {
	case KindInternetData:
		return internetData{h}, nil
	case KindIP2Location:
		return ip2Location{h, s.Key}, nil
	}
	return ipWhoIs{h}, nil
}

// ParseBaseURL checks a provider address and drops trailing slashes.
func ParseBaseURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(raw), "/"))
	switch {
	case err != nil:
		return nil, errors.New("the address is not a URL")
	case u.Scheme != "http" && u.Scheme != "https":
		return nil, errors.New("the address must start with https:// or http://")
	case u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "":
		return nil, errors.New("the address must name a host, with no user, query or fragment")
	}
	return u, nil
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// httpProvider sends one GET and reads a bounded JSON answer.
type httpProvider struct {
	name   string
	base   *url.URL
	client *http.Client
}

func (h httpProvider) Name() string { return h.name }

// get decodes the answer at u into v. Errors name the provider, never u,
// which can hold a key, and never quote the answer.
func (h httpProvider) get(ctx context.Context, u *url.URL, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return fmt.Errorf("%s: bad request", h.name)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)
	resp, err := h.client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("%s: timed out", h.name)
		}
		return fmt.Errorf("%s: request failed: %s", h.name, scrub(err.Error(), u))
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, MaxResponseBytes))
		return &HTTPError{Provider: h.name, Status: resp.StatusCode}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes+1))
	if err != nil {
		return fmt.Errorf("%s: reading the answer failed", h.name)
	}
	if len(body) > MaxResponseBytes {
		return fmt.Errorf("%s: the answer is over %d bytes", h.name, MaxResponseBytes)
	}
	if json.Unmarshal(body, v) != nil {
		return fmt.Errorf("%s: the answer is not the expected JSON", h.name)
	}
	return nil
}

// scrub removes the query of u, which may hold a key, from s.
func scrub(s string, u *url.URL) string {
	if u.RawQuery == "" {
		return s
	}
	return strings.ReplaceAll(s, u.RawQuery, "…")
}

// location checks what a provider said: the country must be an ISO
// 3166-1 alpha-2 code, and coordinates count only when both are present,
// in range and not 0,0. found is false without a country.
func location(country, city string, lat, lon *float64) (Location, bool) {
	cc := strings.ToUpper(strings.TrimSpace(country))
	if len(cc) != 2 || cc[0] < 'A' || cc[0] > 'Z' || cc[1] < 'A' || cc[1] > 'Z' {
		return Location{}, false
	}
	loc := Location{CountryCode: cc}
	if c := strings.TrimSpace(city); c != "-" {
		loc.City = c
	}
	if lat != nil && lon != nil && !math.IsNaN(*lat) && !math.IsNaN(*lon) &&
		math.Abs(*lat) <= 90 && math.Abs(*lon) <= 180 && (*lat != 0 || *lon != 0) {
		la, lo := *lat, *lon
		loc.Latitude, loc.Longitude = &la, &lo
	}
	return loc, true
}

// ChainOptions configure a Chain.
type ChainOptions struct {
	// Providers are asked in this order.
	Providers []Provider
	// Timeout bounds one request; 0 means DefaultLookupTimeout.
	Timeout time.Duration
	// Concurrency bounds requests in flight; 0 means DefaultConcurrency.
	Concurrency int
	// Now is the clock; nil means time.Now.
	Now func() time.Time
	// Logger receives failures and cooldowns. Nothing logged names an
	// address, a URL or a key.
	Logger *slog.Logger
}

// ProviderStatus is a provider's state for the status operation.
type ProviderStatus struct {
	Name                string
	Successes           uint64
	Failures            uint64
	ConsecutiveFailures uint64
	CoolingDown         bool
	CooldownUntil       time.Time
	// LastError is the last failure's reason; "" after a success.
	LastError string
}

// Chain asks its providers in order until one knows the address. A
// provider in cooldown is skipped without a request. It is a Remote and
// is safe for concurrent use.
type Chain struct {
	entries []*entry
	timeout time.Duration
	sem     chan struct{}
	now     func() time.Time
	log     *slog.Logger
}

type entry struct {
	p  Provider
	mu sync.Mutex
	st ProviderStatus
}

// NewChain returns a chain. It sends nothing until asked.
func NewChain(o ChainOptions) *Chain {
	c := &Chain{timeout: o.Timeout, now: o.Now, log: o.Logger}
	if c.timeout <= 0 {
		c.timeout = DefaultLookupTimeout
	}
	if o.Concurrency <= 0 {
		o.Concurrency = DefaultConcurrency
	}
	c.sem = make(chan struct{}, o.Concurrency)
	if c.now == nil {
		c.now = time.Now
	}
	if c.log == nil {
		c.log = slog.New(slog.DiscardHandler)
	}
	for _, p := range o.Providers {
		c.entries = append(c.entries, &entry{p: p, st: ProviderStatus{Name: p.Name()}})
	}
	return c
}

// Lookup asks each provider that is not cooling down, in order. Non-public
// addresses are never sent. With every provider cooling down it returns
// at once.
func (c *Chain) Lookup(ctx context.Context, ip netip.Addr) (Location, bool, error) {
	ip = ip.Unmap()
	if !ip.IsValid() || Private(ip) {
		return Location{}, false, nil
	}
	var errs []error
	for _, e := range c.entries {
		if e.coolingDown(c.now()) {
			continue
		}
		loc, found, err := c.ask(ctx, e, ip)
		if ctx.Err() != nil {
			return Location{}, false, ctx.Err()
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if found {
			return loc, true, nil
		}
	}
	return Location{}, false, errors.Join(errs...)
}

func (c *Chain) ask(ctx context.Context, e *entry, ip netip.Addr) (Location, bool, error) {
	select {
	case c.sem <- struct{}{}:
	case <-ctx.Done():
		return Location{}, false, ctx.Err()
	}
	rctx, cancel := context.WithTimeout(ctx, c.timeout)
	loc, found, err := e.p.Lookup(rctx, ip)
	cancel()
	<-c.sem
	if ctx.Err() != nil {
		return Location{}, false, ctx.Err() // the caller gave up; not the provider's fault
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err == nil {
		e.st.Successes++
		e.st.ConsecutiveFailures = 0
		e.st.CooldownUntil = time.Time{}
		e.st.LastError = ""
		return loc, found, nil
	}
	e.st.Failures++
	e.st.ConsecutiveFailures++
	e.st.LastError = err.Error()
	var he *HTTPError
	trips := !errors.As(err, &he) || he.Status == http.StatusForbidden ||
		he.Status == http.StatusTooManyRequests || he.Status >= 500
	if trips && e.st.ConsecutiveFailures >= ProviderFailureThreshold {
		e.st.CooldownUntil = c.now().Add(ProviderCooldown)
		c.log.Warn("GeoIP provider paused after repeated failures", "provider", e.st.Name,
			"failures", e.st.ConsecutiveFailures, "reason", e.st.LastError, "until", e.st.CooldownUntil)
	} else {
		c.log.Debug("GeoIP provider lookup failed", "provider", e.st.Name, "reason", e.st.LastError)
	}
	return Location{}, false, err
}

func (e *entry) coolingDown(now time.Time) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return now.Before(e.st.CooldownUntil)
}

// Status returns each provider's counters, in order.
func (c *Chain) Status() []ProviderStatus {
	now := c.now()
	out := make([]ProviderStatus, len(c.entries))
	for i, e := range c.entries {
		e.mu.Lock()
		out[i] = e.st
		e.mu.Unlock()
		out[i].CoolingDown = now.Before(out[i].CooldownUntil)
	}
	return out
}
