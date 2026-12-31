package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/analytics"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// retentionService is the dashboard's retention settings over a test
// store.
type retentionService struct {
	*analytics.RetentionSettings
	sums store.Summaries
	now  func() time.Time
}

func (r retentionService) Oldest(ctx context.Context, ret analytics.Retention) (map[store.SummaryLevel]time.Time, error) {
	return analytics.OldestAvailable(ctx, r.sums, ret, r.now())
}

// retentionFor serves the retention settings of s, on c when it is set.
func retentionFor(s store.Store, c *clock) httpapi.RetentionProvider {
	now := func() time.Time { return time.Now().UTC() }
	if c != nil {
		now = c.now
	}
	svc := retentionService{RetentionSettings: &analytics.RetentionSettings{Store: s.Settings()}, sums: s.Summaries(), now: now}
	return func() httpapi.RetentionService { return svc }
}

const retentionPath = "/api/v1/settings/retention"

func retentionOf(t *testing.T, x *site, cookies []*http.Cookie) (int, gen.RetentionSettings) {
	t.Helper()
	w := x.do(t, http.MethodGet, retentionPath, nil, cookies)
	var out gen.RetentionSettings
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s: %v", w.Body, err)
		}
	}
	return w.Code, out
}

// TestRetentionSettingsAPI (#212): an administrator reads the retention
// of each summary level, with the proposed defaults, changes it, and gets
// 422 for an order that would leave a level without its wider rollup; a
// viewer may not read it and a caller without a session gets 401.
func TestRetentionSettingsAPI(t *testing.T) {
	const day = int64(24 * time.Hour / time.Millisecond)
	x := newSite(t)
	admin := x.signIn(t, adminName, adminPassword)

	code, got := retentionOf(t, x, admin)
	if code != http.StatusOK || got.MinuteRetentionMs != 7*day || got.HourRetentionMs != 90*day || got.DayRetentionMs != 365*day {
		t.Fatalf("defaults = %d %+v, want 7, 90 and 365 days", code, got)
	}
	if len(got.Fixed) != 0 {
		t.Fatalf("fixed = %v, want none", got.Fixed)
	}
	for _, o := range []any{got.Oldest.Minute, got.Oldest.Hour, got.Oldest.Day} {
		if b, _ := json.Marshal(o); string(b) != "null" {
			t.Fatalf("oldest on an empty store = %s, want null", b)
		}
	}

	w := x.do(t, http.MethodPatch, retentionPath, map[string]any{"minuteRetentionMs": 2 * day, "hourRetentionMs": 30 * day}, admin)
	if w.Code != http.StatusOK {
		t.Fatalf("patch = %d %s", w.Code, w.Body)
	}
	if code, got = retentionOf(t, x, admin); code != 200 || got.MinuteRetentionMs != 2*day || got.HourRetentionMs != 30*day || got.DayRetentionMs != 365*day {
		t.Fatalf("after patch = %d %+v", code, got)
	}

	for name, body := range map[string]map[string]any{
		"minute over hour": {"minuteRetentionMs": 31 * day},
		"hour over day":    {"hourRetentionMs": 400 * day},
	} {
		if w := x.do(t, http.MethodPatch, retentionPath, body, admin); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s = %d %s, want 422", name, w.Code, w.Body)
		}
	}
	for name, body := range map[string]map[string]any{
		"empty":         {},
		"unknown field": {"weekRetentionMs": day},
		"below minimum": {"minuteRetentionMs": 1000},
	} {
		if w := x.do(t, http.MethodPatch, retentionPath, body, admin); w.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s, want 400", name, w.Code, w.Body)
		}
	}
	if code, got = retentionOf(t, x, admin); got.MinuteRetentionMs != 2*day || got.HourRetentionMs != 30*day {
		t.Fatalf("a refused patch changed the settings: %d %+v", code, got)
	}

	x.createUser(t, admin, userName, userPassword)
	viewer := x.signIn(t, userName, userPassword)
	if code, _ := retentionOf(t, x, viewer); code != http.StatusForbidden {
		t.Fatalf("viewer read = %d, want 403", code)
	}
	if w := x.do(t, http.MethodPatch, retentionPath, map[string]any{"minuteRetentionMs": 3 * day}, viewer); w.Code != http.StatusForbidden {
		t.Fatalf("viewer patch = %d, want 403", w.Code)
	}
	if code, _ := retentionOf(t, x, nil); code != http.StatusUnauthorized {
		t.Fatalf("no session = %d, want 401", code)
	}
}

// TestTrafficGranularityLabelled: a metrics answer says which stored level
// it was read from.
func TestTrafficGranularityLabelled(t *testing.T) {
	x := newSite(t, siteOptions{metrics: seedMetrics})
	admin := x.signIn(t, adminName, adminPassword)
	code, m := traffic(t, x, admin)
	if code != http.StatusOK || m.Interval.Granularity == nil || *m.Interval.Granularity != gen.Minute {
		t.Fatalf("traffic = %d, granularity %v, want minute", code, m.Interval.Granularity)
	}
}
