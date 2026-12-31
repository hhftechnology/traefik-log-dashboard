package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/releases"
)

// fakeReleases is an update checker with a fixed status.
type fakeReleases struct {
	mu        sync.Mutex
	status    releases.Status
	refreshes int
	err       error
}

func (f *fakeReleases) Status(context.Context) releases.Status {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.status
}

func (f *fakeReleases) Refresh(context.Context) (releases.Status, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refreshes++
	return f.status, f.err
}

func yes() *bool { b := true; return &b }
func no() *bool  { b := false; return &b }

// releaseStatus has a newer release and two agents.
func releaseStatus() releases.Status {
	at := time.Date(2026, 12, 30, 6, 0, 0, 0, time.UTC)
	return releases.Status{
		Installed: releases.Installed{Dashboard: "v4.0.0", Agents: []releases.AgentStatus{
			{AgentVersion: releases.AgentVersion{ID: "a1", Name: "edge-01", Version: "v4.0.1", APIVersion: "1.0.0"},
				UpdateAvailable: no(), BelowMinimumSafe: no()},
			{AgentVersion: releases.AgentVersion{ID: "a2", Name: "edge-02", Version: "v3.9.0"},
				UpdateAvailable: yes(), BelowMinimumSafe: yes()},
		}},
		Latest: &releases.Release{
			Version: "v4.0.1", APIVersion: "1.0.0", URL: "https://github.com/hhftechnology/traefik-log-dashboard/releases/tag/v4.0.1",
			MinimumSafe:   releases.MinimumSafe{Dashboard: "v4.0.0", Agent: "v4.0.0", CLI: "v4.0.0"},
			TraefikTested: "v3.8.2",
			Dashboard:     releases.ImageRef{Digest: "sha256:" + strings.Repeat("c", 64), Repositories: []string{"ghcr.io/hhftechnology/traefik-log-dashboard"}},
			Agent:         releases.ImageRef{Digest: "sha256:" + strings.Repeat("b", 64), Repositories: []string{"ghcr.io/hhftechnology/traefik-log-dashboard-agent"}},
			Compatibility: "Synthetic.",
		},
		UpstreamTraefik:  "v3.9.0",
		BelowMinimumSafe: releases.Safety{Dashboard: no()},
		UpdateAvailable:  yes(),
		LastAttempt:      at,
		LastSuccess:      at.Add(time.Second),
		RetryAt:          at.Add(releases.ManualInterval),
	}
}

func decodeStatus(t *testing.T, body []byte) gen.ReleaseStatus {
	t.Helper()
	var st gen.ReleaseStatus
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&st); err != nil {
		t.Fatalf("not a ReleaseStatus: %v: %s", err, body)
	}
	return st
}

func agentIDs(st gen.ReleaseStatus) []string {
	var ids []string
	for _, a := range st.Installed.Agents {
		ids = append(ids, a.AgentId)
	}
	return ids
}

func TestReleaseStatusOperations(t *testing.T) {
	src := &fakeReleases{status: releaseStatus()}
	x := newSite(t, siteOptions{releases: src})
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/releases/status"}, {http.MethodPost, "/api/v1/releases/refresh"},
	} {
		if w := x.do(t, c.method, c.path, nil, nil); w.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s signed out = %d", c.method, c.path, w.Code)
		}
	}
	admin := x.signIn(t, adminName, adminPassword)
	w := x.do(t, http.MethodGet, "/api/v1/releases/status", nil, admin)
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("status = %d %v %s", w.Code, w.Header(), w.Body)
	}
	st := decodeStatus(t, w.Body.Bytes())
	if st.Latest.MustGet().Version != "v4.0.1" || st.UpstreamTraefik.MustGet() != "v3.9.0" || !st.UpdateAvailable.MustGet() ||
		st.BelowMinimumSafe.Dashboard.MustGet() || !st.Failure.IsNull() || strings.Join(agentIDs(st), ",") != "a1,a2" {
		t.Fatalf("status: %s", w.Body)
	}
	if a2 := st.Installed.Agents[1]; !a2.ApiVersion.IsNull() || !a2.BelowMinimumSafe.MustGet() {
		t.Fatalf("agent a2: %+v", a2)
	}

	// settings:read and settings:write are an administrator's.
	for _, role := range []string{"viewer", "operator"} {
		x.createUserRole(t, admin, role+"-user", "synthetic-password-"+role, role)
		c := x.signIn(t, role+"-user", "synthetic-password-"+role)
		for _, op := range []struct{ method, path, perm string }{
			{http.MethodGet, "/api/v1/releases/status", "settings:read"},
			{http.MethodPost, "/api/v1/releases/refresh", "settings:write"},
		} {
			w := x.do(t, op.method, op.path, nil, c)
			if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), op.perm) {
				t.Fatalf("%s %s %s = %d %s", role, op.method, op.path, w.Code, w.Body)
			}
		}
	}
	if src.refreshes != 0 {
		t.Fatalf("refused callers ran %d refreshes", src.refreshes)
	}

	w = x.do(t, http.MethodPost, "/api/v1/releases/refresh", nil, admin)
	if w.Code != http.StatusOK || src.refreshes != 1 {
		t.Fatalf("refresh = %d %s", w.Code, w.Body)
	}
	decodeStatus(t, w.Body.Bytes())

	retry := time.Now().Add(10 * time.Minute).UTC().Truncate(time.Millisecond)
	src.err = &releases.CooldownError{RetryAt: retry}
	w = x.do(t, http.MethodPost, "/api/v1/releases/refresh", nil, admin)
	var e gen.Error
	if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil {
		t.Fatal(err)
	}
	wait, _ := strconv.Atoi(w.Header().Get("Retry-After"))
	if w.Code != http.StatusTooManyRequests || e.Error != "rate_limited" || wait < 590 || wait > 600 ||
		e.Details == nil || (*e.Details)["retryAt"] != retry.Format("2006-01-02T15:04:05.000Z") {
		t.Fatalf("refresh in the cooldown = %d %v %s", w.Code, w.Header(), w.Body)
	}

	src.err = releases.ErrDisabled
	w = x.do(t, http.MethodPost, "/api/v1/releases/refresh", nil, admin)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"update_checks_off"`) {
		t.Fatalf("refresh with checks off = %d %s", w.Code, w.Body)
	}
}

// An administrator limited to some agents sees only those in the status;
// a viewer limited the same way sees only those in the versions report.
func TestReleaseOperationsFilterAgents(t *testing.T) {
	src := &fakeReleases{status: releaseStatus()}
	versions := func(context.Context) ([]releases.AgentVersion, error) {
		return []releases.AgentVersion{
			{ID: "a1", Name: "edge-01", Version: "v4.0.1", APIVersion: "1.0.0"},
			{ID: "a2", Name: "edge-02"},
		}, nil
	}
	x := newSite(t, siteOptions{releases: src, agentVersions: versions})
	admin := x.signIn(t, adminName, adminPassword)

	w := x.do(t, http.MethodGet, "/api/v1/versions", nil, admin)
	if w.Code != http.StatusOK {
		t.Fatalf("versions = %d %s", w.Code, w.Body)
	}
	var v gen.Versions
	dec := json.NewDecoder(strings.NewReader(w.Body.String()))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("not a Versions: %v: %s", err, w.Body)
	}
	if v.Dashboard.Version == "" || v.Dashboard.ApiVersion == "" || !v.Dashboard.BuiltAt.IsNull() || v.TraefikTested == nil ||
		len(v.Agents) != 2 || v.Agents[0].ApiVersion.MustGet() != "1.0.0" || !v.Agents[1].Version.IsNull() {
		t.Fatalf("versions: %s", w.Body)
	}

	u := x.createUser(t, admin, userName, userPassword)
	x.patchUser(t, admin, u.Id, map[string]any{"agentAccess": map[string]any{"all": false, "agentIds": []string{"a1"}}})
	viewer := x.signIn(t, userName, userPassword)
	w = x.do(t, http.MethodGet, "/api/v1/versions", nil, viewer)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "a2") || strings.Contains(w.Body.String(), "edge-02") ||
		!strings.Contains(w.Body.String(), `"a1"`) {
		t.Fatalf("limited viewer's versions = %d %s", w.Code, w.Body)
	}
}
