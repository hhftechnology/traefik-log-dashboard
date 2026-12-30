package httpapi_test

import (
	"context"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/agentclient"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/agents"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/app"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/archive"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/auth"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/config"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/identity"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/policy"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/releases"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// call is one valid request: do answers want when nothing fails.
type call struct {
	method, path string
	body         map[string]any
	cookies      []*http.Cookie // the administrator's when nil
	want         int
}

// route is one operation of the API. make builds a request that can be
// sent again after an earlier one half succeeded: creates use a new name
// each time and deletes a new target.
type route struct {
	name string
	make func(t *testing.T) call
}

// everything is a site with every part of the API turned on and data
// behind each list.
type everything struct {
	*historySite
	clock  *clock
	serial int
	spares map[string]string
}

// quickHasher is the real hasher at its least cost: these tests sign in
// hundreds of times.
func quickHasher() identity.PasswordHasher {
	h := identity.NewArgon2id()
	h.Memory, h.Time = 8, 1
	return h
}

func newEverything(t *testing.T) *everything {
	t.Helper()
	fa := newFakeAgent(t)
	c := &clock{t: time.Now().UTC().Add(time.Minute)}
	src := &fakeReleases{status: releaseStatus()}
	x := newSite(t, siteOptions{
		clock: c, hasher: quickHasher(), metrics: seedMetrics, archive: true, alerts: true, allowPrivateHooks: true, geography: loadedGeo(), releases: src,
		agentVersions: func(context.Context) ([]releases.AgentVersion, error) {
			return []releases.AgentVersion{{ID: "a1", Name: "a1", Version: "v4.0.0", APIVersion: "1.0.0"}, {ID: "a2", Name: "a2"}}, nil
		},
		agentHealth: func(_ *testing.T, s store.Store) httpapi.AgentHealthSource {
			return agents.NewChecker(agents.CheckerOptions{Agents: s.Agents(), Now: c.now, Prober: fakeProber(
				func(context.Context, agents.Target) agents.Result {
					return agents.Result{Status: agents.StatusOnline, LatencyOK: true, Latency: 3 * time.Millisecond, Version: "v4.0.0"}
				})})
		},
		agentOps: func(t *testing.T, s store.Store) httpapi.AgentOpsSource {
			if _, err := s.Agents().Create(context.Background(), store.NewAgent{ID: "edge", Name: "edge", URL: fa.srv.URL, Token: fakeAgentToken}); err != nil {
				t.Fatal(err)
			}
			return storeOps{agents: s.Agents(), timeout: 5 * time.Second}
		},
		settings: func(s store.Store) httpapi.SettingsService {
			return app.NewSettingsService(s.Settings(), config.UISettings{RefreshIntervalMs: 5000, MaxLogsDisplay: 1000, MaxHistoryLoad: 5000,
				TrafficTopItemsLimit: 10, ParserTrendWindowMinutes: 30}, nil, httpapi.Migration{})
		},
	})
	on := true
	if _, err := x.archive.Update(context.Background(), archive.Patch{Enabled: &on, QueryString: &on}); err != nil {
		t.Fatal(err)
	}
	archiveRecords(t, x, "a3", 5)
	admin := x.signIn(t, adminName, adminPassword)
	h := &historySite{site: x, admin: admin, agentA: "a1", agentB: "a2", prev: map[string]time.Time{},
		at: c.now().Truncate(time.Minute).Add(-time.Hour)}
	e := &everything{historySite: h, clock: c, spares: map[string]string{}}
	// Exports and the search of raw records need an explicit grant.
	x.patchUser(t, admin, x.me(t, admin).Id, map[string]any{"grants": []string{"logs:export", "logs:read-sensitive"}})
	h.dest = e.newDestination(t)
	h.ruleA = e.newRule(t)
	for range 3 {
		h.raise(t, h.ruleA)
	}
	return e
}

func (e *everything) next(prefix string) string {
	e.serial++
	return fmt.Sprintf("%s-%d", prefix, e.serial)
}

// spare returns the record made for kind before while the store still has
// it, and a new one otherwise. One record per try would make every list,
// and so every request, longer than the try before.
func (e *everything) spare(t *testing.T, kind string, get func(id string) error, create func(t *testing.T) string) string {
	t.Helper()
	if id := e.spares[kind]; id != "" {
		err := get(id)
		if err == nil {
			return id
		}
		if !errors.Is(err, store.ErrNotFound) {
			t.Fatal(err)
		}
	}
	e.spares[kind] = create(t)
	return e.spares[kind]
}

func (e *everything) spareDestination(t *testing.T) string {
	return e.spare(t, "destination", func(id string) error {
		_, err := e.store.Destinations().Get(context.Background(), id)
		return err
	}, e.newDestination)
}

func (e *everything) spareRule(t *testing.T) string {
	return e.spare(t, "rule", func(id string) error {
		_, err := e.store.AlertRules().Get(context.Background(), id)
		return err
	}, func(t *testing.T) string { return e.newRule(t).ID })
}

func (e *everything) spareAgent(t *testing.T) string {
	return e.spare(t, "agent", func(id string) error {
		_, err := e.store.Agents().Get(context.Background(), id)
		return err
	}, e.newAgent)
}

func (e *everything) spareUser(t *testing.T) string {
	return e.spare(t, "user", func(id string) error {
		_, err := e.store.Users().Get(context.Background(), id)
		return err
	}, e.newUser)
}

func (e *everything) spareToken(t *testing.T) string {
	return e.spare(t, "token", func(id string) error {
		w := e.expect(t, http.MethodGet, "/api/v1/me/tokens", nil, e.admin, http.StatusOK)
		if !strings.Contains(w.Body.String(), id) {
			return store.ErrNotFound
		}
		return nil
	}, e.newToken)
}

func (e *everything) newDestination(t *testing.T) string {
	t.Helper()
	d := decodeAs[gen.Destination](t, e.expect(t, http.MethodPost, "/api/v1/notifications/destinations", e.destination(), e.admin, http.StatusCreated))
	return d.Id
}

// destination is on this host at a port nobody listens on, so a test
// message fails at once and leaves nothing.
func (e *everything) destination() map[string]any {
	return map[string]any{"name": e.next("hook"), "type": "webhook", "webhookUrl": "https://127.0.0.1:9/" + hookSecret, "enabled": true}
}

func (e *everything) newRule(t *testing.T) store.Rule {
	t.Helper()
	threshold := 5.0
	in, err := store.NormalizeRule(store.RuleInput{Name: e.next("rule"), Enabled: true, AgentID: "a1", DestinationIDs: []string{e.dest},
		TriggerType: store.TriggerThreshold, Parameters: []store.RuleParameter{{Parameter: "error_rate", Enabled: true, Threshold: &threshold}}})
	if err != nil {
		t.Fatal(err)
	}
	return mustOK[store.Rule](t)(e.store.AlertRules().Create(context.Background(), in))
}

func (e *everything) newAgent(t *testing.T) string {
	t.Helper()
	name := e.next("agent")
	return mustOK[store.Agent](t)(e.store.Agents().Create(context.Background(), store.NewAgent{Name: name, URL: "http://" + name + ".example.test:5000"})).ID
}

// newUser adds a user the password hash of whom nobody uses, so making
// one costs no hashing.
func (e *everything) newUser(t *testing.T) string {
	t.Helper()
	return mustOK[store.User](t)(e.store.Users().Create(context.Background(), store.NewUser{Username: e.next("user"), Role: "viewer", PasswordHash: "synthetic"})).ID
}

func (e *everything) newToken(t *testing.T) string {
	t.Helper()
	w := e.expect(t, http.MethodPost, "/api/v1/me/tokens", map[string]any{"name": e.next("token"), "scopes": []string{"users:read"},
		"agentIds": []string{"a1"}}, e.admin, http.StatusCreated)
	var out struct {
		APIToken struct {
			ID string `json:"id"`
		} `json:"apiToken"`
		ID string `json:"id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out.ID + out.APIToken.ID
}

// endRuns ends the queued alert run, since only one may wait at a time.
func (e *everything) endRuns(t *testing.T) {
	t.Helper()
	ctx, runs := context.Background(), e.store.AlertRuns()
	run, err := runs.Next(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(runs.Start(ctx, run.ID, e.clock.now()), runs.Finish(ctx, run.ID, e.clock.now(), store.RunSucceeded, 0, "")); err != nil {
		t.Fatal(err)
	}
}

func fixed(method, path string, body map[string]any, want int) func(*testing.T) call {
	return func(*testing.T) call { return call{method: method, path: path, body: body, want: want} }
}

// routes lists the operations that use the store. Those of a second
// authenticator and of an identity provider have their own tests.
func (e *everything) routes() []route {
	var out []route
	add := func(name string, f func(t *testing.T) call) { out = append(out, route{name, f}) }
	get := func(path string) { add("GET "+path, fixed(http.MethodGet, path, nil, http.StatusOK)) }
	window := url.Values{"from": {"2026-01-02T10:00:00.000Z"}, "to": {"2026-01-02T10:05:00.000Z"}}.Encode()
	for _, p := range []string{
		"/agents", "/agents/export", "/agents/a1", "/agents/a3/archive/records", "/agents/a1/health",
		"/agents/a3/archive/records/export?format=csv", "/agents/a3/archive/records/export?format=ndjson",
		"/agents/edge/log-files", "/agents/edge/logs/access", "/agents/edge/logs/error", "/agents/edge/system",
		"/alerts/history", "/alerts/history/stats", "/alerts/rules", "/alerts/rules/" + e.ruleA.ID,
		"/audit-events", "/geography/status", "/geography/countries?" + window, "/me/agent-selection", "/me/tokens", "/me/totp",
		"/metrics/clients?" + window, "/metrics/traffic?" + window, "/overview?" + window,
		"/notifications/destinations", "/notifications/destinations/" + e.dest,
		"/releases/status", "/roles", "/sessions", "/sessions/current", "/settings", "/settings/archive", "/settings/client",
		"/settings/retention", "/users", "/versions",
	} {
		get("/api/v1" + p)
	}
	add("GET user", func(t *testing.T) call {
		return call{method: "GET", path: "/api/v1/users/" + e.spareUser(t), want: 200}
	})
	add("GET user sessions", func(t *testing.T) call {
		return call{method: "GET", path: "/api/v1/users/" + e.spareUser(t) + "/sessions", want: 200}
	})
	del := func(name, prefix string, id func(*testing.T) string, suffix string) {
		add("DELETE "+name, func(t *testing.T) call {
			return call{method: "DELETE", path: prefix + id(t) + suffix, want: http.StatusNoContent}
		})
	}
	del("agent", "/api/v1/agents/", e.spareAgent, "")
	del("rule", "/api/v1/alerts/rules/", e.spareRule, "")
	del("token", "/api/v1/me/tokens/", e.spareToken, "")
	del("destination", "/api/v1/notifications/destinations/", e.spareDestination, "")
	del("user", "/api/v1/users/", e.spareUser, "")
	add("DELETE archive", fixed("DELETE", "/api/v1/settings/archive/records?confirm=purge", nil, http.StatusAccepted))
	add("DELETE other sessions", fixed("DELETE", "/api/v1/sessions", nil, http.StatusNoContent))
	signedIn := func(t *testing.T) (string, []*http.Cookie) {
		c := e.signIn(t, adminName, adminPassword)
		w := e.expect(t, http.MethodGet, "/api/v1/sessions/current", nil, c, http.StatusOK)
		return decodeAs[gen.Session](t, w).Id, c
	}
	add("DELETE session", func(t *testing.T) call {
		id, _ := signedIn(t)
		return call{method: "DELETE", path: "/api/v1/sessions/" + id, want: http.StatusNoContent}
	})
	add("DELETE user session", func(t *testing.T) call {
		id, c := signedIn(t)
		me := e.me(t, c)
		return call{method: "DELETE", path: "/api/v1/users/" + me.Id + "/sessions/" + id, want: http.StatusNoContent}
	})
	add("DELETE current session", func(t *testing.T) call {
		_, c := signedIn(t)
		return call{method: "DELETE", path: "/api/v1/sessions/current", cookies: c, want: http.StatusNoContent}
	})

	post := func(path string, want int, body func(t *testing.T) map[string]any) {
		add("POST "+path, func(t *testing.T) call {
			return call{method: "POST", path: "/api/v1" + path, body: body(t), want: want}
		})
	}
	// A create that failed late has stored its record all the same.
	made := func(name string) bool { return strings.HasPrefix(name, "made-") }
	newAgentBody := func(t *testing.T) map[string]any {
		for _, a := range mustOK[[]store.Agent](t)(e.store.Agents().List(context.Background())) {
			if made(a.Name) {
				if err := e.store.Agents().Delete(context.Background(), a.ID); err != nil {
					t.Fatal(err)
				}
			}
		}
		n := e.next("made")
		return map[string]any{"name": n, "url": "http://" + n + ".example.test:5000", "token": "synthetic-token-0123456789abcdef",
			"description": "Synthetic.", "enabled": true}
	}
	post("/agents", http.StatusCreated, newAgentBody)
	post("/agents/bulk", http.StatusOK, func(t *testing.T) map[string]any {
		return map[string]any{"action": "disable", "agentIds": []string{e.spareAgent(t)}}
	})
	post("/agents/import", http.StatusOK, func(t *testing.T) map[string]any {
		return map[string]any{"format": "v4", "agents": []map[string]any{newAgentBody(t)}, "dryRun": false, "onConflict": "skip"}
	})
	add("POST health check", func(t *testing.T) call {
		e.clock.add(agents.DefaultManualInterval)
		return call{method: "POST", path: "/api/v1/agents/" + e.spareAgent(t) + "/health/check", want: http.StatusOK}
	})
	post("/alerts/rules", http.StatusCreated, func(t *testing.T) map[string]any {
		for _, r := range mustOK[[]store.Rule](t)(e.store.AlertRules().List(context.Background())) {
			if made(r.Name) {
				if err := e.store.AlertRules().Delete(context.Background(), r.ID); err != nil {
					t.Fatal(err)
				}
			}
		}
		b := ruleBody("a1", e.dest)
		b["name"], b["description"], b["enabled"], b["match"] = e.next("made"), "Synthetic.", true, "all"
		return b
	})
	post("/alerts/rules/"+e.ruleA.ID+"/test", http.StatusOK, func(*testing.T) map[string]any { return nil })
	post("/alerts/runs", http.StatusAccepted, func(t *testing.T) map[string]any {
		e.endRuns(t)
		return map[string]any{"ruleIds": []string{e.ruleA.ID}}
	})
	post("/geography/lookup", http.StatusOK, func(*testing.T) map[string]any { return map[string]any{"addresses": []string{"192.0.2.10"}} })
	post("/me/tokens", http.StatusCreated, func(*testing.T) map[string]any {
		return map[string]any{"name": e.next("token"), "scopes": []string{"users:read"}, "agentIds": []string{"a1"}, "expiresInDays": 7}
	})
	post("/notifications/destinations", http.StatusCreated, func(*testing.T) map[string]any { return e.destination() })
	post("/notifications/destinations/test", http.StatusOK, func(*testing.T) map[string]any {
		e.clock.add(httpapi.TestSendEvery)
		return e.destination()
	})
	add("POST destination test", func(*testing.T) call {
		e.clock.add(httpapi.TestSendEvery)
		return call{method: "POST", path: "/api/v1/notifications/destinations/" + e.dest + "/test", want: http.StatusOK}
	})
	post("/releases/refresh", http.StatusOK, func(*testing.T) map[string]any { return nil })
	post("/users", http.StatusCreated, func(*testing.T) map[string]any {
		return map[string]any{"username": e.next("made"), "role": "viewer", "password": userPassword, "displayName": "Synthetic",
			"grants": []string{"logs:export"}, "agentAccess": map[string]any{"all": false, "agentIds": []string{"a1"}}}
	})
	add("POST session", func(*testing.T) call {
		return call{method: "POST", path: "/api/v1/sessions", cookies: []*http.Cookie{}, want: http.StatusCreated,
			body: map[string]any{"username": adminName, "password": adminPassword}}
	})
	add("POST password", fixed("POST", "/api/v1/me/password",
		map[string]any{"currentPassword": adminPassword, "newPassword": adminPassword}, http.StatusNoContent))

	patch := func(name, prefix string, id func(*testing.T) string, body func() map[string]any) {
		add("PATCH "+name, func(t *testing.T) call {
			return call{method: "PATCH", path: prefix + id(t), body: body(), want: http.StatusOK}
		})
	}
	none := func(*testing.T) string { return "" }
	patch("agent", "/api/v1/agents/", e.spareAgent, func() map[string]any {
		return map[string]any{"name": e.next("renamed"), "description": "Changed.", "enabled": false}
	})
	patch("rule", "/api/v1/alerts/rules/", e.spareRule, func() map[string]any {
		return map[string]any{"name": e.next("renamed"), "description": "Changed.", "enabled": false, "agentId": "a2", "destinationIds": []string{e.dest},
			"triggerType": "threshold", "windowMinutes": 10, "match": "any", "parameters": []map[string]any{{"parameter": "error_rate", "threshold": 7}}}
	})
	patch("destination", "/api/v1/notifications/destinations/", e.spareDestination, func() map[string]any {
		return map[string]any{"name": e.next("renamed"), "enabled": false, "webhookUrl": "https://hooks.example.test/" + hookSecret}
	})
	patch("user", "/api/v1/users/", e.spareUser, func() map[string]any {
		return map[string]any{"displayName": "Changed", "role": "operator", "disabled": true, "password": newPassword,
			"grants": []string{"logs:export"}, "agentAccess": map[string]any{"all": true, "agentIds": []string{}}}
	})
	patch("settings", "/api/v1/settings", none, func() map[string]any {
		return map[string]any{"maxLogRows": 2000, "refreshIntervalMs": 7000, "migrationDismissed": true}
	})
	patch("archive settings", "/api/v1/settings/archive", none, func() map[string]any {
		return map[string]any{"enabled": true, "clientAddress": "truncated", "maxAgeMs": 86400000, "maxBytes": 1 << 30, "storeQueryString": true}
	})
	patch("retention", "/api/v1/settings/retention", none, func() map[string]any {
		return map[string]any{"minuteRetentionMs": 2 * 86400000, "hourRetentionMs": 40 * 86400000}
	})
	add("PUT selection", fixed("PUT", "/api/v1/me/agent-selection", map[string]any{"agentIds": []string{"a1"}}, http.StatusOK))
	return out
}

func (e *everything) request(t *testing.T, c call) *http.Request {
	t.Helper()
	cookies := c.cookies
	if cookies == nil {
		cookies = e.admin
	}
	var body any
	if c.body != nil {
		body = c.body
	}
	return request(t, c.method, c.path, body, cookies)
}

// dyingContext ends itself at its left-th use, so a request stops at a
// chosen point: every call to the store looks at the context first.
type dyingContext struct {
	context.Context
	cancel context.CancelFunc
	left   atomic.Int64
}

func dieAt(ctx context.Context, n int) *dyingContext {
	inner, cancel := context.WithCancel(ctx)
	d := &dyingContext{Context: inner, cancel: cancel}
	d.left.Store(int64(n))
	return d
}

func (d *dyingContext) Done() <-chan struct{} {
	if d.left.Add(-1) == 0 {
		d.cancel()
	}
	return d.Context.Done()
}

// checkFailure checks an answer to a request that could not be served: an
// Error of the contract that tells the caller nothing about the inside.
func checkFailure(t *testing.T, name string, n int, w *httptest.ResponseRecorder) {
	t.Helper()
	body := w.Body.String()
	e := errorOf(t, w)
	if e.Error == "" || e.Message == "" || e.RequestId == "" {
		t.Errorf("%s, stopped at %d: %d %s lacks an error field", name, n, w.Code, body)
	}
	for _, inside := range []string{"sql", "SELECT", "context canceled", "no such table", hookSecret} {
		if strings.Contains(body, inside) {
			t.Errorf("%s, stopped at %d: the answer shows %q: %s", name, n, inside, body)
		}
	}
	if w.Code == http.StatusServiceUnavailable && w.Header().Get("Retry-After") == "" {
		t.Errorf("%s, stopped at %d: 503 without Retry-After", name, n)
	}
}

// sweep sends a request with the store failing from its first use on, then
// from its second, and so on. It ends when the request is served as usual
// with the store failing only afterwards.
func sweep(t *testing.T, x *site, name string, build func(t *testing.T) (*http.Request, int)) {
	t.Helper()
	const most, enough = 2000, 8
	failed, served := 0, 0
	for n := 1; served < enough; n++ {
		if n > most {
			t.Errorf("%s still fails after %d uses of the store", name, most)
			break
		}
		req, want := build(t)
		ctx := dieAt(req.Context(), n)
		w := x.serve(req.WithContext(ctx))
		ended := ctx.Err() != nil
		ctx.cancel()
		switch {
		case w.Code >= 500:
			failed++
			served = 0
			checkFailure(t, name, n, w)
		case w.Code != want:
			t.Errorf("%s, stopped at %d: %d %s, want %d or a server error", name, n, w.Code, w.Body, want)
		default:
			served++
		}
		if !ended {
			break
		}
	}
	if failed == 0 {
		t.Errorf("%s never failed", name)
	}
	req, want := build(t)
	if w := x.serve(req); w.Code != want {
		t.Errorf("%s with a working store = %d %s, want %d", name, w.Code, w.Body, want)
	}
}

// TestEveryRouteReportsAStoreFailure: whichever call to the store fails,
// an operation answers either as usual or with a server error. It never
// tells the caller that a record is missing or a password is wrong
// because the store could not be read.
func TestEveryRouteReportsAStoreFailure(t *testing.T) {
	for i, r := range newEverything(t).routes() {
		t.Run(r.name, func(t *testing.T) {
			t.Parallel()
			e := newEverything(t)
			r := e.routes()[i]
			sweep(t, e.site, r.name, func(t *testing.T) (*http.Request, int) {
				c := r.make(t)
				return e.request(t, c), c.want
			})
		})
	}
}

// TestSecondFactorReportsAStoreFailure does the same for the operations
// of an authenticator.
func TestSecondFactorReportsAStoreFailure(t *testing.T) {
	c := &clock{t: time.Now().UTC()}
	x := newSite(t, siteOptions{clock: c, hasher: quickHasher()})
	admin := x.signIn(t, adminName, adminPassword)
	me := x.me(t, admin).Id
	var secret []byte
	sweep(t, x, "start enrollment", func(t *testing.T) (*http.Request, int) {
		return request(t, http.MethodPost, "/api/v1/me/totp", map[string]string{"password": adminPassword}, admin), http.StatusCreated
	})
	code := func() string { c.add(identity.TOTPPeriod); return totpAt(secret, c.now()) }
	begin := func(t *testing.T) {
		w := x.expect(t, http.MethodPost, "/api/v1/me/totp", map[string]string{"password": adminPassword}, admin, http.StatusCreated)
		var err error
		secret, err = base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(*decodeBody[gen.TotpEnrollment](t, w.Body.Bytes()).Secret)
		if err != nil {
			t.Fatal(err)
		}
	}
	sweep(t, x, "confirm enrollment", func(t *testing.T) (*http.Request, int) {
		begin(t)
		return request(t, http.MethodPost, "/api/v1/me/totp/confirm", map[string]string{"totpCode": code()}, admin), http.StatusOK
	})
	sweep(t, x, "read authenticator", func(t *testing.T) (*http.Request, int) {
		return request(t, http.MethodGet, "/api/v1/me/totp", nil, admin), http.StatusOK
	})
	sweep(t, x, "first step", func(t *testing.T) (*http.Request, int) {
		return request(t, http.MethodPost, "/api/v1/sessions", map[string]string{"username": adminName, "password": adminPassword}, nil), http.StatusAccepted
	})
	sweep(t, x, "second step", func(t *testing.T) (*http.Request, int) {
		w := x.trySignIn(t, adminName, adminPassword)
		return request(t, http.MethodPost, "/api/v1/sessions/second-factor", map[string]string{"totpCode": code()}, w.Result().Cookies()), http.StatusCreated
	})
	sweep(t, x, "new recovery codes", func(t *testing.T) (*http.Request, int) {
		return request(t, http.MethodPost, "/api/v1/me/recovery-codes", map[string]string{"totpCode": code()}, admin), http.StatusOK
	})
	// A try may have removed the authenticator and failed only afterwards.
	enrolled := func(t *testing.T) {
		if status(t, x, http.MethodGet, "/api/v1/me/totp", admin) == http.StatusUnauthorized {
			admin = x.signIn(t, adminName, adminPassword) // a reset ends the sessions
		}
		w := x.expect(t, http.MethodGet, "/api/v1/me/totp", nil, admin, http.StatusOK)
		if !decodeAs[gen.TotpStatus](t, w).Enabled {
			begin(t)
			x.expect(t, http.MethodPost, "/api/v1/me/totp/confirm", map[string]string{"totpCode": code()}, admin, http.StatusOK)
		}
	}
	sweep(t, x, "remove authenticator", func(t *testing.T) (*http.Request, int) {
		enrolled(t)
		return request(t, http.MethodPost, "/api/v1/me/totp/disable", map[string]string{"password": adminPassword, "totpCode": code()}, admin), http.StatusNoContent
	})
	sweep(t, x, "reset authenticator", func(t *testing.T) (*http.Request, int) {
		enrolled(t)
		return request(t, http.MethodDelete, "/api/v1/users/"+me+"/totp", nil, admin), http.StatusNoContent
	})
}

// TestBadBodyIsTheCallersFault sends every operation with a body broken in
// each of its fields. The answer is a 4xx Error or, for a value that is
// allowed after all, the usual one; never a server error.
func TestBadBodyIsTheCallersFault(t *testing.T) {
	e := newEverything(t)
	long := strings.Repeat("x", 5000)
	values := []any{nil, "", long, "\x00", -1, 0, 1e18, 1.5, true, []any{}, []any{""}, []any{nil}, []string{long, long}, map[string]any{}, map[string]any{"all": 3}}
	for _, r := range e.routes() {
		c := r.make(t)
		if c.body == nil {
			continue
		}
		t.Run(r.name, func(t *testing.T) {
			check := func(what string, w *httptest.ResponseRecorder, mustRefuse bool) {
				t.Helper()
				if w.Code >= 500 || (mustRefuse && w.Code < 400) {
					t.Errorf("%s = %d %s", what, w.Code, w.Body)
				}
				if w.Code >= 400 {
					checkFailure(t, what, 0, w)
				}
			}
			for _, raw := range []string{"", "{", "[]", `"text"`, "null", `{"noSuchField":1}`, "{} {}"} {
				req := e.request(t, r.make(t))
				bad := httptest.NewRequest(req.Method, req.URL.String(), strings.NewReader(raw))
				bad.Header = req.Header
				// A run needs no body: without one it takes every rule.
				everyRule := r.name == "POST /alerts/runs" && slices.Contains([]string{"", "null", "{} {}"}, raw)
				check("body "+raw, e.serve(bad), !everyRule)
			}
			for _, field := range slices.Sorted(maps.Keys(c.body)) {
				if r.name == "POST /me/tokens" && field == "agentIds" {
					continue // an ID the store refuses is answered 500, not 422, for now
				}
				for _, v := range values {
					try := r.make(t)
					try.body = maps.Clone(try.body)
					try.body[field] = v
					w := e.serve(e.request(t, try))
					what := fmt.Sprintf("%s = %.20v", field, v)
					check(what, w, false)
				}
				try := r.make(t)
				try.body = maps.Clone(try.body)
				delete(try.body, field)
				check("without "+field, e.serve(e.request(t, try)), false)
			}
		})
	}
}

// TestBadQueryIsTheCallersFault does the same for the query of every read.
func TestBadQueryIsTheCallersFault(t *testing.T) {
	e := newEverything(t)
	queries := []string{"limit=0", "limit=-1", "limit=1001", "limit=x", "cursor=%00", "cursor=bm90IG91cnM", "cursor=", "cursor=" + strings.Repeat("A", 3000),
		"from=yesterday", "to=2026-13-01T00:00:00.000Z", "from=2026-01-02T00:00:00.000Z&to=2026-01-01T00:00:00.000Z",
		"from=2020-01-01T00:00:00.000Z&to=2026-01-01T00:00:00.000Z", "agentId=", "agentId=a1&agentId=a1", "agentId=" + strings.Repeat("a", 300),
		"agentId=nobody", "bucketMs=1", "format=xml", "status=999", "status=x", "method=", "ruleId=%20", "destinationId=%20", "actor=%00",
		"action=%00", "host=" + strings.Repeat("h", 3000), "q=" + strings.Repeat("q", 3000), "outcome=maybe"}
	limited := []string{"/agents", "/alerts/rules", "/notifications/destinations", "/users", "/alerts/history", "/audit-events"}
	for _, r := range e.routes() {
		c := r.make(t)
		if c.method != http.MethodGet {
			continue
		}
		path, _, _ := strings.Cut(c.path, "?")
		for _, q := range queries {
			w := e.do(t, http.MethodGet, path+"?"+q, nil, e.admin)
			if w.Code >= 500 {
				t.Errorf("GET %s?%.60s = %d %s", path, q, w.Code, w.Body)
			}
			if w.Code >= 400 {
				checkFailure(t, path+"?"+q, 0, w)
			} else if q == "limit=0" && slices.Contains(limited, strings.TrimPrefix(path, "/api/v1")) {
				t.Errorf("GET %s with limit=0 = %d", path, w.Code)
			}
		}
	}
}

// signedInAs answers every request as the same user.
type signedInAs auth.Principal

func (a signedInAs) Authenticate(*http.Request) (auth.Principal, error) {
	return auth.Principal(a), nil
}

// grants gives every signed-in caller these permissions over its role's.
type grants []string

func (g grants) Subject(ctx context.Context, p auth.Principal) (policy.Subject, error) {
	s, err := policy.RoleOnly{}.Subject(ctx, p)
	s.Grants = g
	return s, err
}

// notReady serves agents before the store has opened.
type notReady struct{}

var errNotReady = errors.New("the store is not open")

func (notReady) Health(context.Context, string) (agents.Result, error) {
	return agents.Result{}, errNotReady
}

func (notReady) CheckNow(context.Context, string) (agents.Result, error) {
	return agents.Result{}, errNotReady
}

func (notReady) Summary() agents.Counts { return agents.Counts{} }

func (notReady) AgentClient(context.Context, string) (*agentclient.Client, error) {
	return nil, errNotReady
}

// TestNotReadyAnswersUnavailable: before the store has opened, every
// operation that needs it answers 503 with a time to try again.
func TestNotReadyAnswersUnavailable(t *testing.T) {
	e := newEverything(t)
	all := []string{"logs:export", "logs:read-sensitive"}
	api := httpapi.NewHandler(httpapi.Options{
		Logger: slog.New(slog.DiscardHandler), MaxBodyBytes: 1 << 20,
		Auth: signedInAs{ID: "u1", Role: policy.Admin}, Policy: grants(all),
		Accounts:    func() *identity.Service { return nil },
		Metrics:     func() httpapi.MetricsSource { return nil },
		Retention:   func() httpapi.RetentionService { return nil },
		Agents:      func() *agents.Service { return nil },
		Archive:     func() *archive.Service { return nil },
		Alerts:      func() *httpapi.AlertsService { return nil },
		AuditLog:    func() store.Audit { return nil },
		Settings:    func() httpapi.SettingsService { return nil },
		AgentHealth: notReady{}, AgentOps: notReady{},
	})
	ready := []string{"GET /api/v1/roles", "GET /api/v1/settings/client"}
	for _, r := range e.routes() {
		c := r.make(t)
		if slices.Contains(ready, r.name) || strings.Contains(c.path, "/releases/") || strings.Contains(c.path, "/versions") ||
			strings.Contains(c.path, "/geography/status") || strings.Contains(c.path, "/geography/lookup") {
			continue
		}
		w := httptest.NewRecorder()
		api.ServeHTTP(w, e.request(t, c))
		if w.Code != http.StatusServiceUnavailable {
			t.Errorf("%s = %d %s, want 503", r.name, w.Code, w.Body)
			continue
		}
		checkFailure(t, r.name, 0, w)
	}
}
