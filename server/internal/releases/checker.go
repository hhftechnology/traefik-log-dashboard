package releases

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"regexp"
	"strconv"
	"sync"
	"time"
)

// The update checker reads public release metadata only: the latest
// release of this project on GitHub, its release.json, and the latest
// Traefik release. It sends no query, cookie, instance ID or local value,
// only a fixed User-Agent, and it never runs, downloads or applies
// anything a release describes (#227).
const (
	// Repository is the project whose releases are checked.
	Repository = "hhftechnology/traefik-log-dashboard"
	// UpstreamTraefik is the Traefik project, shown as its own value.
	UpstreamTraefik = "traefik/traefik"
	// UserAgent is the only header the checker sets.
	UserAgent = "traefik-log-dashboard-update-check"

	// Interval is the time between scheduled checks.
	Interval = 12 * time.Hour
	// ManualInterval is the shortest time between a check and a
	// refresh an administrator asks for, and the shortest rate-limit
	// backoff.
	ManualInterval = 15 * time.Minute
	// MaxBodyBytes bounds every answer the checker reads.
	MaxBodyBytes = 2 << 20

	maxBackoff      = 7 * 24 * time.Hour
	checkTimeout    = 30 * time.Second
	maxStartupDelay = 2 * time.Minute
	maxRedirects    = 3
	apiHost         = "api.github.com"
	downloadHost    = "github.com"
	assetHost       = "release-assets.githubusercontent.com"
)

// redirectAllowed maps the host a request starts at to the one host its
// redirects may lead to, over https. The API never redirects elsewhere;
// release downloads go to GitHub's asset host.
var redirectAllowed = map[string]string{
	apiHost:      apiHost,
	downloadHost: assetHost,
}

// AgentSource lists the registered agents and the version each last
// reported.
type AgentSource func(ctx context.Context) ([]AgentVersion, error)

// Options configure a Checker.
type Options struct {
	// Disabled turns update checks off: the checker then never makes a
	// request (DASHBOARD_UPDATE_CHECKS=off).
	Disabled bool
	// Installed is the dashboard's own release.
	Installed string
	// Agents lists the agents' versions; nil lists none.
	Agents AgentSource
	// Transport carries the requests; nil uses a copy of the default
	// transport (which honours the proxy environment variables).
	Transport http.RoundTripper
	// Now is the clock; nil is time.Now.
	Now func() time.Time
	// StartupDelay is how long Run waits before its first check; nil
	// waits a random time up to two minutes.
	StartupDelay func() time.Duration
	Logger       *slog.Logger
}

// ErrDisabled answers a refresh while update checks are turned off.
var ErrDisabled = errors.New("update checks are turned off")

// CooldownError answers a refresh asked for too soon after the last check,
// or while GitHub's rate limit lasts.
type CooldownError struct{ RetryAt time.Time }

func (e *CooldownError) Error() string {
	return "update check refused until " + e.RetryAt.UTC().Format(time.RFC3339)
}

// Checker checks for new releases at start, every Interval and when an
// administrator asks, one check at a time. A failed check keeps the last
// good result.
type Checker struct {
	o      Options
	client *http.Client

	mu sync.Mutex
	// base is the context of Run, so checks stop at shutdown.
	base context.Context
	// running is open while a check runs, and closed when it ends.
	running     chan struct{}
	attempted   time.Time
	limited     time.Time
	latest      *Release
	upstream    string
	lastSuccess time.Time
	failure     string
}

// NewChecker returns a checker. It makes no request until Run, Check or
// Refresh is called, and never one when o.Disabled is set.
func NewChecker(o Options) *Checker {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if o.StartupDelay == nil {
		o.StartupDelay = func() time.Duration { return rand.N(maxStartupDelay) }
	}
	t := o.Transport
	if t == nil {
		t = http.DefaultTransport.(*http.Transport).Clone()
	}
	return &Checker{
		o:    o,
		base: context.Background(),
		// No cookie jar and no timeout of its own: each check has one.
		client: &http.Client{Transport: t, CheckRedirect: checkRedirect},
	}
}

// Run checks once after the startup delay and then every Interval, later
// while a rate limit lasts, until ctx ends. It returns at once when update
// checks are off.
func (c *Checker) Run(ctx context.Context) {
	if c.o.Disabled {
		return
	}
	c.mu.Lock()
	c.base = ctx
	c.mu.Unlock()
	timer := time.NewTimer(c.o.StartupDelay())
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		c.Check(ctx)
		timer.Reset(c.untilNext())
	}
}

// untilNext is the wait before the next scheduled check.
func (c *Checker) untilNext() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	next := c.attempted.Add(Interval)
	if c.limited.After(next) {
		next = c.limited
	}
	return max(time.Minute, next.Sub(c.o.Now()))
}

// Check runs a scheduled check now, unless checks are off, one is running
// or a rate limit lasts. It returns when the check ends.
func (c *Checker) Check(ctx context.Context) {
	c.mu.Lock()
	if c.o.Disabled || c.running != nil || c.o.Now().Before(c.limited) || ctx.Err() != nil {
		c.mu.Unlock()
		return
	}
	done := c.beginLocked()
	c.mu.Unlock()
	c.check(ctx, done)
}

// Refresh runs a check an administrator asked for and returns the status
// after it. It answers ErrDisabled when checks are off and a
// *CooldownError within ManualInterval of the last check or while a rate
// limit lasts. A check already running is joined, not repeated. The check
// goes on if ctx ends first, bounded by its own timeout and by Run's
// context.
func (c *Checker) Refresh(ctx context.Context) (Status, error) {
	if c.o.Disabled {
		return c.Status(ctx), ErrDisabled
	}
	c.mu.Lock()
	done := c.running
	if done == nil {
		if retry := c.retryAtLocked(); !retry.IsZero() {
			c.mu.Unlock()
			return c.Status(ctx), &CooldownError{RetryAt: retry}
		}
		done = c.beginLocked()
		go c.check(c.base, done)
	}
	c.mu.Unlock()
	select {
	case <-done:
	case <-ctx.Done():
	}
	return c.Status(ctx), nil
}

// beginLocked marks a check as running and returns the channel closed when
// it ends.
func (c *Checker) beginLocked() chan struct{} {
	done := make(chan struct{})
	c.running = done
	c.attempted = c.o.Now()
	return done
}

// retryAtLocked is when a refresh is accepted again, or zero when it is
// now.
func (c *Checker) retryAtLocked() time.Time {
	var at time.Time
	if !c.attempted.IsZero() {
		at = c.attempted.Add(ManualInterval)
	}
	if c.limited.After(at) {
		at = c.limited
	}
	if !c.o.Now().Before(at) {
		return time.Time{}
	}
	return at
}

func (c *Checker) check(ctx context.Context, done chan struct{}) {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	rel, upstream, err := c.read(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	defer close(done)
	c.running = nil
	now := c.o.Now()
	if err != nil {
		var limited *rateLimitError
		switch {
		case errors.As(err, &limited):
			c.limited, c.failure = limited.until, FailureRateLimited
		case errors.Is(err, errInvalid):
			c.failure = FailureInvalid
		case errors.Is(err, errRedirect):
			c.failure = FailureRedirect
		case errors.Is(err, errTooLarge):
			c.failure = FailureTooLarge
		default:
			c.failure = FailureUnavailable
		}
		// The last good result stays; Status marks it stale in time.
		c.o.Logger.Warn("update check failed", "failure", c.failure, "err", err)
		return
	}
	c.latest, c.upstream, c.lastSuccess, c.failure, c.limited = &rel, upstream, now, "", time.Time{}
	c.o.Logger.Info("update check done", "latest", rel.Version, "installed", c.o.Installed, "upstream_traefik", upstream)
}

// Status returns the checker's state, with the agents' versions as they
// are now.
func (c *Checker) Status(ctx context.Context) Status {
	c.mu.Lock()
	s := Status{
		Disabled:        c.o.Disabled,
		Checking:        c.running != nil,
		Installed:       Installed{Dashboard: c.o.Installed},
		UpstreamTraefik: c.upstream,
		LastAttempt:     c.attempted,
		LastSuccess:     c.lastSuccess,
		Failure:         c.failure,
	}
	if c.latest != nil {
		rel := *c.latest
		s.Latest = &rel
	}
	if !c.o.Disabled {
		s.RetryAt = c.retryAtLocked()
	}
	now := c.o.Now()
	c.mu.Unlock()
	s.Stale = s.LastSuccess.IsZero() || !now.Before(s.LastSuccess.Add(Interval+time.Hour))
	if s.Latest != nil {
		s.UpdateAvailable = older(s.Installed.Dashboard, s.Latest.Version)
		s.BelowMinimumSafe.Dashboard = older(s.Installed.Dashboard, s.Latest.MinimumSafe.Dashboard)
	}
	if c.o.Agents != nil {
		list, err := c.o.Agents(ctx)
		if err != nil {
			c.o.Logger.Warn("agent versions are not available", "err", err)
		}
		for _, a := range list {
			as := AgentStatus{AgentVersion: a}
			if s.Latest != nil {
				as.UpdateAvailable = older(a.Version, s.Latest.Version)
				as.BelowMinimumSafe = older(a.Version, s.Latest.MinimumSafe.Agent)
			}
			s.Installed.Agents = append(s.Installed.Agents, as)
		}
	}
	return s
}

// ghRelease is the part of a GitHub release the checker reads. Every other
// field, the release notes and asset URLs included, is ignored.
type ghRelease struct {
	Tag         string `json:"tag_name"`
	Draft       bool   `json:"draft"`
	Prerelease  bool   `json:"prerelease"`
	PublishedAt string `json:"published_at"`
}

// upstreamTag is a Traefik release tag without a pre-release part.
var upstreamTag = regexp.MustCompile(`^v[0-9]{1,4}\.[0-9]{1,4}\.[0-9]{1,4}$`)

// read fetches and checks the latest release, its manifest and the latest
// Traefik release. Any failure fails the whole check.
func (c *Checker) read(ctx context.Context) (Release, string, error) {
	var gh ghRelease
	if err := c.getJSON(ctx, "https://"+apiHost+"/repos/"+Repository+"/releases/latest", &gh); err != nil {
		return Release{}, "", err
	}
	if gh.Draft || gh.Prerelease || len(gh.Tag) > 64 || !releaseVersion.MatchString(gh.Tag) {
		return Release{}, "", fmt.Errorf("%w: latest release tag %q", errInvalid, gh.Tag)
	}
	// The address is built from a checked tag, never taken from the answer.
	body, err := c.get(ctx, "https://"+downloadHost+"/"+Repository+"/releases/download/"+gh.Tag+"/release.json")
	if err != nil {
		return Release{}, "", err
	}
	m, err := Parse(body)
	if err != nil {
		return Release{}, "", fmt.Errorf("%w: %w", errInvalid, err)
	}
	if m.Version != gh.Tag {
		return Release{}, "", fmt.Errorf("%w: release.json is for %s, the release is %s", errInvalid, m.Version, gh.Tag)
	}
	var up ghRelease
	if err := c.getJSON(ctx, "https://"+apiHost+"/repos/"+UpstreamTraefik+"/releases/latest", &up); err != nil {
		return Release{}, "", err
	}
	if up.Draft || up.Prerelease || !upstreamTag.MatchString(up.Tag) {
		return Release{}, "", fmt.Errorf("%w: latest Traefik tag %q", errInvalid, up.Tag)
	}
	rel := Release{
		Version:       m.Version,
		APIVersion:    m.APIVersion,
		URL:           "https://github.com/" + Repository + "/releases/tag/" + m.Version,
		MinimumSafe:   m.MinimumSafe,
		TraefikTested: m.Traefik.Tag,
		Dashboard:     ImageRef{Digest: m.Images.Dashboard.Digest, Repositories: m.Images.Dashboard.Repositories},
		Agent:         ImageRef{Digest: m.Images.Agent.Digest, Repositories: m.Images.Agent.Repositories},
		Compatibility: m.Compatibility,
	}
	if t, err := time.Parse(time.RFC3339, gh.PublishedAt); err == nil {
		rel.PublishedAt = t.UTC()
	}
	return rel, up.Tag, nil
}

var (
	errInvalid  = errors.New("invalid release metadata")
	errRedirect = errors.New("redirect refused")
	errTooLarge = errors.New("answer too large")
)

// rateLimitError is GitHub's rate limit, until a time.
type rateLimitError struct{ until time.Time }

func (e *rateLimitError) Error() string {
	return "GitHub rate limit until " + e.until.UTC().Format(time.RFC3339)
}

func (c *Checker) getJSON(ctx context.Context, url string, out any) error {
	body, err := c.get(ctx, url)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("%w: %w", errInvalid, err)
	}
	return nil
}

// get fetches url with nothing but the User-Agent header and returns at
// most MaxBodyBytes of a 200 answer.
func (c *Checker) get(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header = http.Header{"User-Agent": {UserAgent}}
	res, err := c.client.Do(req)
	if err != nil {
		if errors.Is(err, errRedirect) {
			return nil, errRedirect
		}
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
		if until, ok := rateLimitUntil(res, c.o.Now()); ok {
			return nil, &rateLimitError{until: until}
		}
		return nil, fmt.Errorf("%s answered %d", res.Request.URL.Host, res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, MaxBodyBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > MaxBodyBytes {
		return nil, errTooLarge
	}
	return body, nil
}

// checkRedirect lets a request follow at most maxRedirects redirects, over
// https, to the one host redirectAllowed names for where it started.
func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirects {
		return errRedirect
	}
	want, ok := redirectAllowed[via[0].URL.Host]
	if !ok || req.URL.Scheme != "https" || req.URL.Host != want || req.URL.User != nil {
		return errRedirect
	}
	// The client adds the previous address as Referer; nothing but the
	// User-Agent is sent.
	req.Header.Del("Referer")
	return nil
}

// rateLimitUntil reads GitHub's rate-limit answer: 429, or 403 with no
// requests remaining or a Retry-After. The wait is at least
// ManualInterval, follows Retry-After and X-RateLimit-Reset, and is never
// more than a week, whatever the headers say.
func rateLimitUntil(res *http.Response, now time.Time) (time.Time, bool) {
	h := res.Header
	if res.StatusCode != http.StatusTooManyRequests &&
		(res.StatusCode != http.StatusForbidden || (h.Get("X-RateLimit-Remaining") != "0" && h.Get("Retry-After") == "")) {
		return time.Time{}, false
	}
	until := now.Add(ManualInterval)
	if s, err := strconv.ParseInt(h.Get("Retry-After"), 10, 32); err == nil && s > 0 {
		until = later(until, now.Add(time.Duration(s)*time.Second))
	} else if t, err := http.ParseTime(h.Get("Retry-After")); err == nil {
		until = later(until, t)
	}
	if reset, err := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64); err == nil && reset > 0 && reset < 1<<40 {
		until = later(until, time.Unix(reset, 0))
	}
	if limit := now.Add(maxBackoff); until.After(limit) {
		until = limit
	}
	return until, true
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}
