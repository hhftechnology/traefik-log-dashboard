package releases

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// The addresses the checker asks, as the fake transport serves them.
const (
	latestURL   = "https://api.github.com/repos/hhftechnology/traefik-log-dashboard/releases/latest"
	traefikURL  = "https://api.github.com/repos/traefik/traefik/releases/latest"
	downloadFmt = "https://github.com/hhftechnology/traefik-log-dashboard/releases/download/%s/release.json"
	assetURL    = "https://release-assets.githubusercontent.com/synthetic-asset/release.json"
)

// fakeClock is a clock the test moves by hand.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *fakeClock {
	return &fakeClock{t: time.Date(2026, 12, 30, 6, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// fakeTransport answers the checker's requests from handlers keyed by
// URL, and records every request it sees. An address without a handler
// fails the request, as an unreachable host would.
type fakeTransport struct {
	mu       sync.Mutex
	handlers map[string]http.HandlerFunc
	requests []*http.Request
	// fail, when set, fails every request (offline).
	fail error
}

func newTransport() *fakeTransport {
	return &fakeTransport{handlers: map[string]http.HandlerFunc{}}
}

func (t *fakeTransport) handle(url string, h http.HandlerFunc) {
	t.mu.Lock()
	t.handlers[url] = h
	t.mu.Unlock()
}

func (t *fakeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	t.mu.Lock()
	t.requests = append(t.requests, req.Clone(req.Context()))
	h, ok := t.handlers[req.URL.String()]
	fail := t.fail
	t.mu.Unlock()
	if fail != nil {
		return nil, fail
	}
	if !ok {
		return nil, fmt.Errorf("fake transport: no route to %s", req.URL)
	}
	rec := httptest.NewRecorder()
	h(rec, req)
	res := rec.Result()
	res.Request = req
	return res, nil
}

func (t *fakeTransport) count() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.requests)
}

func (t *fakeTransport) urls() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []string
	for _, r := range t.requests {
		out = append(out, r.URL.String())
	}
	return out
}

// manifestFixture returns api/release/fixtures/valid.json with the changes
// edit makes to it.
func manifestFixture(t *testing.T, edit func(m map[string]any)) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "api", "release", "fixtures", "valid.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	if edit != nil {
		edit(m)
	}
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// release is a GitHub release as the API returns it, with fields the
// checker ignores.
func release(tag string) map[string]any {
	return map[string]any{
		"tag_name": tag, "draft": false, "prerelease": false,
		"published_at": "2026-12-01T10:00:00Z", "html_url": "https://github.com/example/ignored",
		"body": "Synthetic release notes; never run.",
	}
}

// serveRelease sets up a full, good answer: the dashboard's latest release
// tag, a redirect to the asset host, the manifest, and Traefik's latest.
func serveRelease(ft *fakeTransport, tag string, manifest []byte) {
	ft.handle(latestURL, func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, release(tag)) })
	ft.handle(fmt.Sprintf(downloadFmt, tag), func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, assetURL, http.StatusFound)
	})
	ft.handle(assetURL, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(manifest)
	})
	ft.handle(traefikURL, func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, release("v3.9.0")) })
}

func agentsOf(list ...AgentVersion) AgentSource {
	return func(context.Context) ([]AgentVersion, error) { return list, nil }
}

func newTestChecker(ft *fakeTransport, clk *fakeClock, installed string, agents AgentSource) *Checker {
	return NewChecker(Options{
		Installed: installed,
		Transport: ft,
		Now:       clk.Now,
		Agents:    agents,
	})
}

func boolp(b bool) *bool { return &b }

func eqBool(a, b *bool) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func show(b *bool) string {
	if b == nil {
		return "nil"
	}
	return strconv.FormatBool(*b)
}

func TestCheckerStates(t *testing.T) {
	ctx := context.Background()
	good := func(t *testing.T) []byte { return manifestFixture(t, nil) } // v4.0.1, minimum safe v4.0.0

	t.Run("fresh install", func(t *testing.T) {
		ft, clk := newTransport(), newClock()
		serveRelease(ft, "v4.0.1", good(t))
		c := newTestChecker(ft, clk, "v4.0.1", agentsOf(AgentVersion{ID: "agt_01", Name: "edge-01", Version: "v4.0.1", APIVersion: "1.0.0"}))
		before := c.Status(ctx)
		if before.Latest != nil || !before.LastSuccess.IsZero() || before.Failure != "" || !before.Stale {
			t.Fatalf("before any check: %+v", before)
		}
		c.Check(ctx)
		st := c.Status(ctx)
		if st.Failure != "" || st.Latest == nil || st.Latest.Version != "v4.0.1" {
			t.Fatalf("status after a good check: failure %q, latest %+v", st.Failure, st.Latest)
		}
		if !eqBool(st.UpdateAvailable, boolp(false)) || !eqBool(st.BelowMinimumSafe.Dashboard, boolp(false)) {
			t.Fatalf("update %s, below minimum %s; want false, false", show(st.UpdateAvailable), show(st.BelowMinimumSafe.Dashboard))
		}
		if st.UpstreamTraefik != "v3.9.0" || st.Latest.TraefikTested != "v3.8.2" {
			t.Fatalf("upstream %q, tested %q; want v3.9.0 and v3.8.2 apart", st.UpstreamTraefik, st.Latest.TraefikTested)
		}
		if !st.LastSuccess.Equal(clk.Now()) || st.Stale {
			t.Fatalf("last success %v, stale %v", st.LastSuccess, st.Stale)
		}
		if len(st.Installed.Agents) != 1 || !eqBool(st.Installed.Agents[0].BelowMinimumSafe, boolp(false)) {
			t.Fatalf("agents %+v", st.Installed.Agents)
		}
	})

	t.Run("newer release", func(t *testing.T) {
		ft, clk := newTransport(), newClock()
		serveRelease(ft, "v4.0.1", good(t))
		c := newTestChecker(ft, clk, "v4.0.0", nil)
		c.Check(ctx)
		st := c.Status(ctx)
		if !eqBool(st.UpdateAvailable, boolp(true)) || !eqBool(st.BelowMinimumSafe.Dashboard, boolp(false)) {
			t.Fatalf("update %s, below minimum %s; want true, false", show(st.UpdateAvailable), show(st.BelowMinimumSafe.Dashboard))
		}
		if st.Latest.URL != "https://github.com/hhftechnology/traefik-log-dashboard/releases/tag/v4.0.1" {
			t.Fatalf("release URL %q is not built from the tag", st.Latest.URL)
		}
	})

	t.Run("below minimum safe", func(t *testing.T) {
		ft, clk := newTransport(), newClock()
		m := manifestFixture(t, func(m map[string]any) {
			m["version"] = "v4.2.0"
			m["minimumSafe"] = map[string]any{"dashboard": "v4.1.0", "agent": "v4.1.0", "cli": "v4.1.0"}
		})
		serveRelease(ft, "v4.2.0", m)
		c := newTestChecker(ft, clk, "v4.0.3", agentsOf(
			AgentVersion{ID: "agt_01", Name: "edge-01", Version: "v4.1.0"},
			AgentVersion{ID: "agt_02", Name: "edge-02", Version: "4.0.9"},
			AgentVersion{ID: "agt_03", Name: "edge-03", Version: "dev"},
			AgentVersion{ID: "agt_04", Name: "edge-04"},
		))
		c.Check(ctx)
		st := c.Status(ctx)
		if !eqBool(st.BelowMinimumSafe.Dashboard, boolp(true)) {
			t.Fatalf("dashboard below minimum %s; want true", show(st.BelowMinimumSafe.Dashboard))
		}
		want := []*bool{boolp(false), boolp(true), nil, nil}
		if len(st.Installed.Agents) != len(want) {
			t.Fatalf("agents %+v", st.Installed.Agents)
		}
		for i, a := range st.Installed.Agents {
			if !eqBool(a.BelowMinimumSafe, want[i]) {
				t.Errorf("agent %s (%q) below minimum %s; want %s", a.ID, a.Version, show(a.BelowMinimumSafe), show(want[i]))
			}
		}
	})

	t.Run("offline", func(t *testing.T) {
		ft, clk := newTransport(), newClock()
		ft.fail = errors.New("dial tcp: no route to host")
		c := newTestChecker(ft, clk, "v4.0.0", nil)
		c.Check(ctx)
		st := c.Status(ctx)
		if st.Failure != FailureUnavailable || st.Latest != nil || !st.LastSuccess.IsZero() || !st.LastAttempt.Equal(clk.Now()) {
			t.Fatalf("offline status: %+v", st)
		}
		if st.UpdateAvailable != nil || st.BelowMinimumSafe.Dashboard != nil {
			t.Fatalf("unknown comparisons must be nil: update %s, below %s", show(st.UpdateAvailable), show(st.BelowMinimumSafe.Dashboard))
		}
	})

	t.Run("rate limited 403", func(t *testing.T) {
		ft, clk := newTransport(), newClock()
		reset := clk.Now().Add(40 * time.Minute)
		ft.handle(latestURL, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(reset.Unix(), 10))
			w.WriteHeader(http.StatusForbidden)
		})
		c := newTestChecker(ft, clk, "v4.0.0", nil)
		c.Check(ctx)
		st := c.Status(ctx)
		if st.Failure != FailureRateLimited || !st.RetryAt.Equal(reset) {
			t.Fatalf("failure %q retry at %v; want rate_limited at %v", st.Failure, st.RetryAt, reset)
		}
		n := ft.count()
		clk.Advance(20 * time.Minute)
		c.Check(ctx)
		if _, err := c.Refresh(ctx); !isCooldown(err, reset) {
			t.Fatalf("refresh while rate limited: %v; want a cooldown until %v", err, reset)
		}
		if ft.count() != n {
			t.Fatalf("checks while rate limited made %d more requests", ft.count()-n)
		}
	})

	t.Run("rate limited 429", func(t *testing.T) {
		ft, clk := newTransport(), newClock()
		ft.handle(latestURL, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Retry-After", "3600")
			w.WriteHeader(http.StatusTooManyRequests)
		})
		c := newTestChecker(ft, clk, "v4.0.0", nil)
		c.Check(ctx)
		st := c.Status(ctx)
		if want := clk.Now().Add(time.Hour); st.Failure != FailureRateLimited || !st.RetryAt.Equal(want) {
			t.Fatalf("failure %q retry at %v; want rate_limited at %v", st.Failure, st.RetryAt, want)
		}
	})

	t.Run("malformed release.json", func(t *testing.T) {
		ft, clk := newTransport(), newClock()
		bad, err := os.ReadFile(filepath.Join("..", "..", "..", "api", "release", "fixtures", "malformed.json"))
		if err != nil {
			t.Fatal(err)
		}
		serveRelease(ft, "v4.0.1", bad)
		c := newTestChecker(ft, clk, "v4.0.0", nil)
		c.Check(ctx)
		if st := c.Status(ctx); st.Failure != FailureInvalid || st.Latest != nil {
			t.Fatalf("failure %q latest %+v; want invalid_metadata and no release", st.Failure, st.Latest)
		}
	})

	t.Run("manifest for another tag", func(t *testing.T) {
		ft, clk := newTransport(), newClock()
		serveRelease(ft, "v4.0.2", good(t)) // the manifest says v4.0.1
		c := newTestChecker(ft, clk, "v4.0.0", nil)
		c.Check(ctx)
		if st := c.Status(ctx); st.Failure != FailureInvalid || st.Latest != nil {
			t.Fatalf("failure %q latest %+v; want invalid_metadata", st.Failure, st.Latest)
		}
	})

	t.Run("prerelease or bad tag", func(t *testing.T) {
		for _, rel := range []map[string]any{
			{"tag_name": "v4.0.1", "draft": false, "prerelease": true},
			{"tag_name": "v4.0.1", "draft": true, "prerelease": false},
			{"tag_name": "v4.0.1; rm -rf /", "draft": false, "prerelease": false},
			{"tag_name": "../../v4.0.1", "draft": false, "prerelease": false},
		} {
			ft, clk := newTransport(), newClock()
			serveRelease(ft, "v4.0.1", good(t))
			ft.handle(latestURL, func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, rel) })
			c := newTestChecker(ft, clk, "v4.0.0", nil)
			c.Check(ctx)
			if st := c.Status(ctx); st.Failure != FailureInvalid {
				t.Errorf("release %v: failure %q; want invalid_metadata", rel, st.Failure)
			}
			if ft.count() != 1 {
				t.Errorf("release %v: %d requests; want only the first", rel, ft.count())
			}
		}
	})

	t.Run("redirect to a foreign host", func(t *testing.T) {
		ft, clk := newTransport(), newClock()
		serveRelease(ft, "v4.0.1", good(t))
		foreign := "https://downloads.example.test/release.json"
		ft.handle(fmt.Sprintf(downloadFmt, "v4.0.1"), func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, foreign, http.StatusFound)
		})
		ft.handle(foreign, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(good(t)) })
		c := newTestChecker(ft, clk, "v4.0.0", nil)
		c.Check(ctx)
		if st := c.Status(ctx); st.Failure != FailureRedirect || st.Latest != nil {
			t.Fatalf("failure %q latest %+v; want redirect_refused", st.Failure, st.Latest)
		}
		for _, u := range ft.urls() {
			if strings.HasPrefix(u, foreign) {
				t.Fatalf("the foreign host was asked: %v", ft.urls())
			}
		}
	})

	t.Run("redirect over http", func(t *testing.T) {
		ft, clk := newTransport(), newClock()
		serveRelease(ft, "v4.0.1", good(t))
		plain := "http://release-assets.githubusercontent.com/synthetic-asset/release.json"
		ft.handle(fmt.Sprintf(downloadFmt, "v4.0.1"), func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, plain, http.StatusFound)
		})
		c := newTestChecker(ft, clk, "v4.0.0", nil)
		c.Check(ctx)
		if st := c.Status(ctx); st.Failure != FailureRedirect {
			t.Fatalf("failure %q; want redirect_refused", st.Failure)
		}
	})

	t.Run("body over 2 MiB", func(t *testing.T) {
		ft, clk := newTransport(), newClock()
		serveRelease(ft, "v4.0.1", good(t))
		ft.handle(assetURL, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"compatibility":"`+strings.Repeat("a", MaxBodyBytes)+`"}`)
		})
		c := newTestChecker(ft, clk, "v4.0.0", nil)
		c.Check(ctx)
		if st := c.Status(ctx); st.Failure != FailureTooLarge || st.Latest != nil {
			t.Fatalf("failure %q latest %+v; want too_large", st.Failure, st.Latest)
		}
	})

	t.Run("stale data after a later failure", func(t *testing.T) {
		ft, clk := newTransport(), newClock()
		serveRelease(ft, "v4.0.1", good(t))
		c := newTestChecker(ft, clk, "v4.0.0", nil)
		c.Check(ctx)
		first := c.Status(ctx)
		clk.Advance(Interval + 2*time.Hour)
		// The next answer is malformed: it must not replace the good one.
		ft.handle(assetURL, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"schemaVersion":1}`) })
		c.Check(ctx)
		st := c.Status(ctx)
		if st.Failure != FailureInvalid || st.Latest == nil || st.Latest.Version != "v4.0.1" {
			t.Fatalf("failure %q latest %+v; want the good release kept", st.Failure, st.Latest)
		}
		if !st.LastSuccess.Equal(first.LastSuccess) || !st.Stale {
			t.Fatalf("last success %v (was %v), stale %v; want unchanged and stale", st.LastSuccess, first.LastSuccess, st.Stale)
		}
	})
}

func isCooldown(err error, at time.Time) bool {
	var cd *CooldownError
	return errors.As(err, &cd) && cd.RetryAt.Equal(at)
}

// failTransport fails the test on any request.
type failTransport struct{ t *testing.T }

func (f failTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	f.t.Errorf("update checks are off, but a request went to %s", req.URL)
	return nil, errors.New("no requests allowed")
}

func TestOptOutMakesNoRequests(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	c := NewChecker(Options{
		Disabled:     true,
		Installed:    "v4.0.0",
		Transport:    failTransport{t},
		StartupDelay: func() time.Duration { return 0 },
	})
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	select {
	case <-done: // Run returns at once when checks are off.
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return with checks off")
	}
	cancel()
	c.Check(context.Background())
	st, err := c.Refresh(context.Background())
	if !errors.Is(err, ErrDisabled) {
		t.Fatalf("refresh with checks off: %v; want ErrDisabled", err)
	}
	if !st.Disabled || st.Latest != nil || !st.LastAttempt.IsZero() || !st.RetryAt.IsZero() {
		t.Fatalf("status with checks off: %+v", st)
	}
}

// TestRequestsCarryNoLocalData records every request of a full check and
// holds it to the fixed public addresses with nothing but the User-Agent.
func TestRequestsCarryNoLocalData(t *testing.T) {
	ft, clk := newTransport(), newClock()
	serveRelease(ft, "v4.0.1", manifestFixture(t, nil))
	secrets := []string{"agent.internal.example.test", "synthetic-agent-token-0001", "edge-01", "agt_01", "v4.0.0-local"}
	c := newTestChecker(ft, clk, "v4.0.0-local", agentsOf(AgentVersion{
		ID: "agt_01", Name: "edge-01", Version: "v4.0.0",
	}))
	c.Check(context.Background())
	if st := c.Status(context.Background()); st.Failure != "" {
		t.Fatalf("check failed: %q", st.Failure)
	}
	want := []string{latestURL, fmt.Sprintf(downloadFmt, "v4.0.1"), assetURL, traefikURL}
	if got := ft.urls(); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("requests\n got %v\nwant %v", got, want)
	}
	ft.mu.Lock()
	defer ft.mu.Unlock()
	for _, r := range ft.requests {
		if r.Method != http.MethodGet || r.URL.RawQuery != "" || r.URL.Fragment != "" || r.URL.User != nil || r.Body != nil && r.Body != http.NoBody {
			t.Errorf("%s %s carries more than a plain GET", r.Method, r.URL)
		}
		var names []string
		for k := range r.Header {
			names = append(names, k)
		}
		if len(names) != 1 || r.Header.Get("User-Agent") != UserAgent {
			t.Errorf("%s: headers %v; want only User-Agent: %s", r.URL, r.Header, UserAgent)
		}
		dump := r.URL.String() + fmt.Sprint(r.Header)
		for _, s := range secrets {
			if strings.Contains(dump, s) {
				t.Errorf("%s carries the local value %q", r.URL, s)
			}
		}
		t.Logf("recorded: GET %s %v", r.URL, r.Header)
	}
}

func TestRefreshCooldown(t *testing.T) {
	ctx := context.Background()
	ft, clk := newTransport(), newClock()
	serveRelease(ft, "v4.0.1", manifestFixture(t, nil))
	c := newTestChecker(ft, clk, "v4.0.0", nil)
	if _, err := c.Refresh(ctx); err != nil {
		t.Fatalf("first refresh: %v", err)
	}
	n := ft.count()
	first := clk.Now()
	clk.Advance(ManualInterval - time.Second)
	st, err := c.Refresh(ctx)
	if !isCooldown(err, first.Add(ManualInterval)) || !st.RetryAt.Equal(first.Add(ManualInterval)) {
		t.Fatalf("refresh within the cooldown: %v, retry at %v; want a cooldown until %v", err, st.RetryAt, first.Add(ManualInterval))
	}
	if ft.count() != n {
		t.Fatal("a refused refresh made requests")
	}
	clk.Advance(time.Second)
	if _, err := c.Refresh(ctx); err != nil {
		t.Fatalf("refresh after the cooldown: %v", err)
	}
	if ft.count() != 2*n {
		t.Fatalf("refresh after the cooldown made %d requests; want %d", ft.count()-n, n)
	}
	// A scheduled check also starts the cooldown.
	clk.Advance(Interval)
	c.Check(ctx)
	if _, err := c.Refresh(ctx); !isCooldown(err, clk.Now().Add(ManualInterval)) {
		t.Fatalf("refresh just after a scheduled check: %v", err)
	}
}

// blockingTransport holds the first request until released.
type blockingTransport struct {
	*fakeTransport
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (b *blockingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	b.once.Do(func() {
		close(b.started)
		<-b.release
	})
	return b.fakeTransport.RoundTrip(req)
}

func TestOneCheckAtATime(t *testing.T) {
	ft, clk := newTransport(), newClock()
	serveRelease(ft, "v4.0.1", manifestFixture(t, nil))
	bt := &blockingTransport{fakeTransport: ft, started: make(chan struct{}), release: make(chan struct{})}
	c := NewChecker(Options{Installed: "v4.0.0", Transport: bt, Now: clk.Now})
	ctx := context.Background()
	first := make(chan error, 1)
	go func() { _, err := c.Refresh(ctx); first <- err }()
	<-bt.started
	if st := c.Status(ctx); !st.Checking {
		t.Fatal("status does not show the running check")
	}
	// A scheduled check while one runs does nothing; a second refresh
	// joins the running check: with its context already ended it returns
	// at once, with no cooldown error and no request of its own.
	c.Check(ctx)
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if st, err := c.Refresh(gone); err != nil || !st.Checking {
		t.Fatalf("second refresh during the check: %v, checking %v; want to join it", err, st.Checking)
	}
	// The held request is recorded only once released; a second check's
	// requests would pass the hold and be recorded at once.
	if n := ft.count(); n != 0 {
		t.Fatalf("%d requests recorded while the first check is held; want none", n)
	}
	close(bt.release)
	if err := <-first; err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if ft.count() != 4 {
		t.Fatalf("%d requests; want one check of 4", ft.count())
	}
	if st := c.Status(ctx); st.Checking || st.Latest == nil {
		t.Fatalf("after the check: %+v", st)
	}
}

func TestRunChecksAndStops(t *testing.T) {
	ft := newTransport()
	serveRelease(ft, "v4.0.1", manifestFixture(t, nil))
	c := NewChecker(Options{Installed: "v4.0.0", Transport: ft, StartupDelay: func() time.Duration { return 0 }})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for c.Status(ctx).LastSuccess.IsZero() {
		if time.Now().After(deadline) {
			t.Fatal("Run made no check at start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop when its context ended")
	}
	if ft.count() != 4 {
		t.Fatalf("%d requests; want one check", ft.count())
	}
}

func TestRateLimitBackoff(t *testing.T) {
	now := time.Date(2026, 12, 30, 6, 0, 0, 0, time.UTC)
	res := func(code int, h map[string]string) *http.Response {
		r := &http.Response{StatusCode: code, Header: http.Header{}}
		for k, v := range h {
			r.Header.Set(k, v)
		}
		return r
	}
	for _, tc := range []struct {
		name  string
		res   *http.Response
		until time.Duration
		ok    bool
	}{
		{"403 without limit headers", res(403, nil), 0, false},
		{"500", res(500, map[string]string{"Retry-After": "60"}), 0, false},
		{"403 remaining 0", res(403, map[string]string{"X-RateLimit-Remaining": "0"}), ManualInterval, true},
		{"429 short Retry-After", res(429, map[string]string{"Retry-After": "5"}), ManualInterval, true},
		{"429 Retry-After date", res(429, map[string]string{"Retry-After": now.Add(2 * time.Hour).Format(http.TimeFormat)}), 2 * time.Hour, true},
		{"reset years away", res(403, map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": strconv.FormatInt(now.AddDate(5, 0, 0).Unix(), 10)}), maxBackoff, true},
		{"Retry-After huge", res(429, map[string]string{"Retry-After": "2000000000"}), maxBackoff, true},
	} {
		until, ok := rateLimitUntil(tc.res, now)
		if ok != tc.ok || ok && !until.Equal(now.Add(tc.until)) {
			t.Errorf("%s: %v %v; want %v %v", tc.name, until, ok, now.Add(tc.until), tc.ok)
		}
	}
}

func TestOlder(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want *bool
	}{
		{"v4.0.0", "v4.0.1", boolp(true)},
		{"4.0.1", "v4.0.1", boolp(false)},
		{"v4.1.0", "v4.0.9", boolp(false)},
		{"v4.10.0", "v4.9.0", boolp(false)},
		{"v4.0.0-rc.1", "v4.0.0", boolp(true)},
		{"v4.0.0-rc.2", "v4.0.0-rc.10", boolp(true)},
		{"v4.0.0-alpha", "v4.0.0-1", boolp(false)},
		{"dev", "v4.0.0", nil},
		{"", "v4.0.0", nil},
		{"v4.0", "v4.0.0", nil},
		{"v4.0.0+build.1", "v4.0.0", nil},
	} {
		if got := older(tc.a, tc.b); !eqBool(got, tc.want) {
			t.Errorf("older(%q, %q) = %s; want %s", tc.a, tc.b, show(got), show(tc.want))
		}
	}
}
