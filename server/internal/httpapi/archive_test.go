package httpapi_test

import (
	"bufio"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/archive"
	archivesink "github.com/hhftechnology/traefik-log-dashboard/server/internal/archive/sink"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/ingest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// audits collects audit events.
type audits struct {
	mu     sync.Mutex
	events []httpapi.AuditEvent
}

func (a *audits) record(_ context.Context, e httpapi.AuditEvent) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.events = append(a.events, e)
}

func (a *audits) actions() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []string
	for _, e := range a.events {
		out = append(out, e.Action)
	}
	return out
}

func (a *audits) last() httpapi.AuditEvent {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.events[len(a.events)-1]
}

// archiveSite is a site with the archive on, truncated client addresses
// and query strings stored, holding n records of each agent.
func archiveSite(t *testing.T, n int, agents ...string) (*site, *audits) {
	t.Helper()
	a := &audits{}
	x := newSite(t, siteOptions{archive: true, audit: a.record})
	on, trunc, q := true, archive.ClientTruncated, true
	if _, err := x.archive.Update(context.Background(), archive.Patch{Enabled: &on, ClientAddress: &trunc, QueryString: &q}); err != nil {
		t.Fatal(err)
	}
	for _, agent := range agents {
		archiveRecords(t, x, agent, n)
	}
	return x, a
}

// archiveRecords ingests n records for agent through the archive sink,
// one second apart up to now.
func archiveRecords(t *testing.T, x *site, agent string, n int) {
	t.Helper()
	end := time.Now().UTC().Truncate(time.Second)
	b := &ingest.Batch{AgentID: agent}
	for i := range n {
		raw, _ := json.Marshal(map[string]any{
			"timestamp":  end.Add(-time.Duration(n-1-i) * time.Second).Format("2006-01-02T15:04:05.000Z"),
			"clientHost": "203.0.113.77", "requestMethod": "GET", "requestHost": agent + ".example.test",
			"requestPath": fmt.Sprintf("/p/%d?q=secret", i), "downstreamStatus": 200 + (i%5)*100, "durationMs": i,
			"downstreamContentBytes": 100, "routerName": "r", "serviceName": "=cmd|' /C calc'!A0", "entryPointName": "web",
		})
		b.Records = append(b.Records, ingest.Record{Offset: int64(i + 1), Record: raw})
	}
	sink := &archivesink.Sink{Svc: x.archive}
	err := x.store.Ingest().Commit(context.Background(), store.IngestBatch{AgentID: agent,
		Progress: []store.IngestProgress{{Source: "access", Generation: 1, Offset: int64(n), Seq: int64(n)}}},
		func(ctx context.Context, tx store.Tx) error { return sink.Apply(ctx, tx, b) })
	if err != nil {
		t.Fatal(err)
	}
}

// grantUser creates a user with access to agents and the grants given,
// signed in.
func grantUser(t *testing.T, x *site, admin []*http.Cookie, name string, agents []string, grants ...string) []*http.Cookie {
	t.Helper()
	u := x.createUser(t, admin, name, userPassword)
	if grants == nil {
		grants = []string{}
	}
	x.patchUser(t, admin, u.Id, map[string]any{"agentAccess": map[string]any{"all": false, "agentIds": agents}, "grants": grants})
	return x.signIn(t, name, userPassword)
}

func searchPath(agent string, q url.Values) string {
	p := "/api/v1/agents/" + agent + "/archive/records"
	if len(q) > 0 {
		p += "?" + q.Encode()
	}
	return p
}

func searchPage(t *testing.T, x *site, cookies []*http.Cookie, path string) gen.ArchivePage {
	t.Helper()
	w := x.do(t, http.MethodGet, path, nil, cookies)
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s = %d %s", path, w.Code, w.Body)
	}
	var page gen.ArchivePage
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	return page
}

// TestSearchAuthorizedAgentsOnly: archive search needs the
// logs:read-sensitive grant, which no role holds (administrators
// included), and an agent the caller may see; a denied agent answers 403
// whether or not it exists.
func TestSearchAuthorizedAgentsOnly(t *testing.T) {
	x, _ := archiveSite(t, 5, "a1", "a2")
	admin := x.signIn(t, adminName, adminPassword)
	raw := grantUser(t, x, admin, "raw-reader", []string{"a1"}, "logs:read-sensitive")
	viewer := grantUser(t, x, admin, "plain-viewer", []string{"a1", "a2"})
	if page := searchPage(t, x, raw, searchPath("a1", nil)); len(page.Items) != 5 || page.Status != "recording" {
		t.Fatalf("granted search = %+v", page)
	}
	for _, c := range []struct {
		who     string
		cookies []*http.Cookie
		agent   string
	}{
		{"granted user, other agent", raw, "a2"},
		{"granted user, unknown agent", raw, "no-such-agent"},
		{"viewer without the grant", viewer, "a1"},
		{"administrator without the grant", admin, "a1"},
	} {
		w := x.do(t, http.MethodGet, searchPath(c.agent, nil), nil, c.cookies)
		if w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "a1.example.test") {
			t.Errorf("%s: %d %s, want 403", c.who, w.Code, w.Body)
		}
	}
	if w := x.do(t, http.MethodGet, searchPath("a1", nil), nil, nil); w.Code != http.StatusUnauthorized {
		t.Errorf("no session: %d", w.Code)
	}
	// The grant applies from the next request.
	me := x.me(t, viewer)
	x.patchUser(t, admin, me.Id, map[string]any{"grants": []string{"logs:read-sensitive"}})
	if page := searchPage(t, x, viewer, searchPath("a2", nil)); len(page.Items) != 5 {
		t.Fatalf("after the grant = %d items", len(page.Items))
	}
}

// TestSearchCursorPaginationAPI: pages follow the cursor with no offsets,
// never repeat or skip a record, and a cursor only continues the search it
// came from.
func TestSearchCursorPaginationAPI(t *testing.T) {
	x, _ := archiveSite(t, 230, "a1", "a2")
	admin := x.signIn(t, adminName, adminPassword)
	raw := grantUser(t, x, admin, "raw-reader", []string{"a1", "a2"}, "logs:read-sensitive")
	var ids []string
	q := url.Values{"limit": {"100"}}
	for pages := 1; ; pages++ {
		page := searchPage(t, x, raw, searchPath("a1", q))
		for _, it := range page.Items {
			ids = append(ids, it.Id)
		}
		next, err := page.NextCursor.Get()
		if err != nil {
			if pages != 3 {
				t.Fatalf("%d pages, want 3", pages)
			}
			break
		}
		q.Set("cursor", next)
	}
	if len(ids) != 230 || len(slices.Compact(slices.Sorted(slices.Values(ids)))) != 230 {
		t.Fatalf("paged %d records, want 230 distinct", len(ids))
	}
	first := searchPage(t, x, raw, searchPath("a1", url.Values{"limit": {"10"}}))
	cursor, _ := first.NextCursor.Get()
	for name, path := range map[string]string{
		"other agent":   searchPath("a2", url.Values{"cursor": {cursor}}),
		"other filters": searchPath("a1", url.Values{"cursor": {cursor}, "status": {"5xx"}}),
		"forged":        searchPath("a1", url.Values{"cursor": {"a1AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"}}),
	} {
		w := x.do(t, http.MethodGet, path, nil, raw)
		if w.Code != http.StatusBadRequest || decodeErrorBody(t, w.Body.Bytes()).Error != "cursor_invalid" {
			t.Errorf("%s: %d %s, want 400 cursor_invalid", name, w.Code, w.Body)
		}
	}
	for name, path := range map[string]string{
		"limit too large": searchPath("a1", url.Values{"limit": {"1001"}}),
		"bad status":      searchPath("a1", url.Values{"status": {"6xx"}}),
		"from after to":   searchPath("a1", url.Values{"from": {"2026-02-01T00:00:00.000Z"}, "to": {"2026-01-01T00:00:00.000Z"}}),
	} {
		if w := x.do(t, http.MethodGet, path, nil, raw); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d, want 400", name, w.Code)
		}
	}
	// Filters and what each record shows.
	page := searchPage(t, x, raw, searchPath("a1", url.Values{"status": {"5xx"}, "pathPrefix": {"/p/1"}}))
	for _, it := range page.Items {
		st, _ := it.Status.Get()
		path, _ := it.Path.Get()
		ip, _ := it.ClientIp.Get()
		qs, _ := it.QueryString.Get()
		if st < 500 || !strings.HasPrefix(path, "/p/1") || ip != "203.0.113.0" || qs != "q=[redacted]" {
			t.Fatalf("filtered item %+v", it)
		}
	}
	if len(page.Items) == 0 {
		t.Fatal("filters matched nothing")
	}
}

// TestSearchCacheIsolatedPerPrincipal: an answer depends on who asks, so
// no cache may keep it or serve it to anyone else, and two callers with
// different agents get their own agent's records only.
func TestSearchCacheIsolatedPerPrincipal(t *testing.T) {
	x, _ := archiveSite(t, 3, "a1", "a2")
	admin := x.signIn(t, adminName, adminPassword)
	one := grantUser(t, x, admin, "reader-one", []string{"a1"}, "logs:read-sensitive")
	two := grantUser(t, x, admin, "reader-two", []string{"a2"}, "logs:read-sensitive")
	w := x.do(t, http.MethodGet, searchPath("a1", nil), nil, one)
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" ||
		!strings.Contains(w.Header().Get("Vary"), "Cookie") || !strings.Contains(w.Header().Get("Vary"), "X-API-Key") {
		t.Fatalf("headers %v", w.Header())
	}
	if w := x.do(t, http.MethodGet, searchPath("a1", nil), nil, two); w.Code != http.StatusForbidden {
		t.Fatalf("second caller on the first's agent = %d %s", w.Code, w.Body)
	}
	for _, it := range searchPage(t, x, two, searchPath("a2", nil)).Items {
		if h, _ := it.Host.Get(); h != "a2.example.test" {
			t.Fatalf("second caller saw %s", h)
		}
	}
}

func exportPath(agent string, q url.Values) string {
	return "/api/v1/agents/" + agent + "/archive/records/export?" + q.Encode()
}

// TestExportRequiresPermissionAndAudited: export needs the logs:export
// grant for the agent; the query string is left out without
// logs:read-sensitive; every export is audited with who, which agent and
// which filters (not their values); CSV cells that a spreadsheet would run
// as formulas are defused.
func TestExportRequiresPermissionAndAudited(t *testing.T) {
	x, a := archiveSite(t, 12, "a1")
	admin := x.signIn(t, adminName, adminPassword)
	searcher := grantUser(t, x, admin, "raw-reader", []string{"a1"}, "logs:read-sensitive")
	exporter := grantUser(t, x, admin, "exporter", []string{"a1"}, "logs:export")
	both := grantUser(t, x, admin, "both-grants", []string{"a1"}, "logs:export", "logs:read-sensitive")
	audited := len(a.actions())
	for name, cookies := range map[string][]*http.Cookie{"search grant only": searcher, "administrator": admin} {
		if w := x.do(t, http.MethodGet, exportPath("a1", nil), nil, cookies); w.Code != http.StatusForbidden {
			t.Errorf("%s: export = %d, want 403", name, w.Code)
		}
	}
	if len(a.actions()) != audited {
		t.Fatalf("refused exports were audited: %v", a.actions())
	}
	w := x.do(t, http.MethodGet, exportPath("a1", url.Values{"status": {"2xx"}}), nil, exporter)
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/x-ndjson" ||
		w.Header().Get("X-Export-Truncated") != "false" || !strings.Contains(w.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("export = %d %v", w.Code, w.Header())
	}
	lines := 0
	sc := bufio.NewScanner(strings.NewReader(w.Body.String()))
	for sc.Scan() {
		var r gen.ArchiveRecord
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			t.Fatal(err)
		}
		if !r.QueryString.IsNull() {
			t.Fatalf("query string exported without logs:read-sensitive: %s", sc.Text())
		}
		lines++
	}
	if lines == 0 || lines > 12 {
		t.Fatalf("exported %d records", lines)
	}
	e := a.last()
	if e.Action != "archive.export" || e.Target != "a1" || e.Actor == "" || e.Detail["records"] != lines ||
		!slices.Equal(e.Detail["filters"].([]string), []string{"status"}) || e.Detail["queryStrings"] != false {
		t.Fatalf("audit event %+v", e)
	}
	if strings.Contains(fmt.Sprint(e.Detail), "2xx") {
		t.Fatal("audit event holds a filter value")
	}
	w = x.do(t, http.MethodGet, exportPath("a1", url.Values{"format": {"csv"}}), nil, both)
	rows, err := csv.NewReader(strings.NewReader(w.Body.String())).ReadAll()
	if err != nil || w.Code != http.StatusOK || len(rows) != 13 || rows[0][0] != "id" {
		t.Fatalf("csv = %d %v %d rows", w.Code, err, len(rows))
	}
	if rows[1][6] != "q=[redacted]" || rows[1][10] != "'=cmd|' /C calc'!A0" {
		t.Fatalf("csv row %v", rows[1])
	}
	if a.last().Detail["queryStrings"] != true || len(a.actions()) != audited+2 {
		t.Fatalf("audit %v", a.actions())
	}
}

const archiveSettingsPath = "/api/v1/settings/archive"

// TestArchiveSettingsAPI: an administrator reads the archive settings (off
// by default), turns it on, changes its budgets and purges it, each change
// audited; out-of-range values answer 400, a purge without confirm=purge
// 400, a viewer 403 and a caller without a session 401.
func TestArchiveSettingsAPI(t *testing.T) {
	a := &audits{}
	x := newSite(t, siteOptions{archive: true, audit: a.record})
	admin := x.signIn(t, adminName, adminPassword)
	viewer := grantUser(t, x, admin, "plain-viewer", []string{"a1"})
	get := func() gen.ArchiveSettings {
		t.Helper()
		w := x.do(t, http.MethodGet, archiveSettingsPath, nil, admin)
		var out gen.ArchiveSettings
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatalf("GET = %d %s", w.Code, w.Body)
		}
		return out
	}
	if s := get(); s.Enabled || s.MaxAgeMs != 3*24*3600*1000 || s.MaxBytes != 1<<30 || s.ClientAddress != "none" ||
		s.StoreQueryString || s.State.Status != "off" || s.State.Records != 0 || !s.State.Range.Oldest.IsNull() {
		t.Fatalf("defaults = %+v", s)
	}
	w := x.do(t, http.MethodPatch, archiveSettingsPath, map[string]any{"enabled": true, "maxAgeMs": 2 * 24 * 3600 * 1000}, admin)
	if w.Code != http.StatusOK {
		t.Fatalf("PATCH = %d %s", w.Code, w.Body)
	}
	if s := get(); !s.Enabled || s.MaxAgeMs != 2*24*3600*1000 || s.State.Status != "recording" {
		t.Fatalf("after PATCH = %+v", s)
	}
	e := a.last()
	if e.Action != "archive.settings.update" || e.Actor == "" || e.Detail["enabled"] == nil || e.Detail["maxAgeMs"] == nil || e.Detail["maxBytes"] != nil {
		t.Fatalf("audit %+v", e)
	}
	for name, body := range map[string]any{
		"age over 7 days":  map[string]any{"maxAgeMs": 8 * 24 * 3600 * 1000},
		"budget too small": map[string]any{"maxBytes": 1 << 20},
		"unknown mode":     map[string]any{"clientAddress": "hashed"},
		"empty":            map[string]any{},
		"unknown field":    map[string]any{"headers": true},
	} {
		if w := x.do(t, http.MethodPatch, archiveSettingsPath, body, admin); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s, want 400", name, w.Code, w.Body)
		}
	}
	if w := x.do(t, http.MethodDelete, archiveSettingsPath+"/records", nil, admin); w.Code != http.StatusBadRequest {
		t.Fatalf("purge without confirm = %d", w.Code)
	}
	archiveRecords(t, x, "a1", 3)
	w = x.do(t, http.MethodDelete, archiveSettingsPath+"/records?confirm=purge", nil, admin)
	var s gen.ArchiveSettings
	if w.Code != http.StatusAccepted || json.Unmarshal(w.Body.Bytes(), &s) != nil || !s.State.Purging || s.State.Records != 3 {
		t.Fatalf("purge = %d %s", w.Code, w.Body)
	}
	if a.last().Action != "archive.purge" {
		t.Fatalf("purge not audited: %v", a.actions())
	}
	for _, c := range []struct {
		method, path string
		cookies      []*http.Cookie
		want         int
	}{
		{http.MethodGet, archiveSettingsPath, viewer, http.StatusForbidden},
		{http.MethodPatch, archiveSettingsPath, viewer, http.StatusForbidden},
		{http.MethodDelete, archiveSettingsPath + "/records?confirm=purge", viewer, http.StatusForbidden},
		{http.MethodGet, archiveSettingsPath, nil, http.StatusUnauthorized},
	} {
		if w := x.do(t, c.method, c.path, map[string]any{"enabled": false}, c.cookies); w.Code != c.want {
			t.Errorf("%s %s = %d, want %d", c.method, c.path, w.Code, c.want)
		}
	}
}

func decodeErrorBody(t *testing.T, b []byte) gen.Error {
	t.Helper()
	var e gen.Error
	if err := json.Unmarshal(b, &e); err != nil {
		t.Fatalf("%s: %v", b, err)
	}
	return e
}
