package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/geo"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
)

// fakeGeo answers from a fixed table and counts lookups. Addresses in
// internal are a configured internal range.
type fakeGeo struct {
	status   geo.Status
	table    map[string]geo.Location
	internal map[string]bool
	lookups  int
}

func (f *fakeGeo) Status() geo.Status { return f.status }

func (f *fakeGeo) LookupAll(ctx context.Context, ips []netip.Addr) []geo.Answer {
	out := make([]geo.Answer, len(ips))
	for i, ip := range ips {
		if !geo.Private(ip) { // the resolver never looks these up
			out[i].Location, out[i].Source, out[i].Err = f.Lookup(ctx, ip)
		}
	}
	return out
}

func (f *fakeGeo) Lookup(_ context.Context, ip netip.Addr) (geo.Location, geo.Source, error) {
	f.lookups++
	if f.internal[ip.String()] {
		return geo.Location{}, geo.SourcePrivate, nil
	}
	if loc, ok := f.table[ip.String()]; ok {
		return loc, geo.SourceLocal, nil
	}
	return geo.Location{}, geo.SourceNone, nil
}

func ptr(f float64) *float64 { return &f }

func loadedGeo() *fakeGeo {
	return &fakeGeo{
		status: geo.Status{Configured: true, Loaded: true, DatabaseType: "GeoLite2-City",
			BuiltAt: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
			Cache:   geo.CacheStats{Entries: 3, MaxEntries: 10000, Hits: 12, Misses: 4}},
		internal: map[string]bool{"198.51.100.23": true},
		table: map[string]geo.Location{
			"192.0.2.10":  {CountryCode: "DE", City: "Berlin", Latitude: ptr(52.52), Longitude: ptr(13.405)},
			"2001:db8::1": {CountryCode: "FR"},
		},
	}
}

func TestGeographyStatus(t *testing.T) {
	x := newSite(t, siteOptions{geography: loadedGeo()})
	x.expect(t, http.MethodGet, "/api/v1/geography/status", nil, nil, http.StatusUnauthorized)
	admin := x.signIn(t, adminName, adminPassword)
	x.createUserRole(t, admin, "viewer1", "viewer-password-long", "viewer")
	viewer := x.signIn(t, "viewer1", "viewer-password-long")

	w := x.expect(t, http.MethodGet, "/api/v1/geography/status", nil, viewer, http.StatusOK)
	matchesSchema(t, "GeographyStatus", w.Body.Bytes())
	st := decodeAs[gen.GeographyStatus](t, w)
	if !st.Available || st.Database.MustGet() != "GeoLite2-City" || st.MaxLookupAddresses != 100 ||
		!st.BuiltAt.MustGet().Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)) ||
		st.Cache.Entries != 3 || st.Cache.MaxEntries != 10000 || st.Cache.Hits != 12 || st.Cache.Misses != 4 {
		t.Fatalf("loaded status = %s", w.Body)
	}

	// A file that failed to load: not available, and no path or error text
	// for anyone, since the contract has no field for them.
	y := newSite(t, siteOptions{geography: &fakeGeo{status: geo.Status{Configured: true,
		Error: "the GeoIP database file does not exist"}}})
	w = y.expect(t, http.MethodGet, "/api/v1/geography/status", nil, y.signIn(t, adminName, adminPassword), http.StatusOK)
	matchesSchema(t, "GeographyStatus", w.Body.Bytes())
	var raw map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	if len(raw) != 7 || raw["available"] != false || raw["database"] != nil || raw["builtAt"] != nil ||
		raw["breakdown"] != "off" || raw["cities"] != "off" {
		t.Fatalf("failed status = %s", w.Body)
	}
}

func TestGeographyLookup(t *testing.T) {
	g := loadedGeo()
	x := newSite(t, siteOptions{geography: g})
	admin := x.signIn(t, adminName, adminPassword)
	addrs := []string{"192.0.2.10", "2001:DB8::1", "10.0.0.1", "::1", "203.0.113.9", "::ffff:192.0.2.10", "fe80::1", "198.51.100.23", "100.64.0.1"}
	// Addresses come back in their canonical form.
	canonical := []string{"192.0.2.10", "2001:db8::1", "10.0.0.1", "::1", "203.0.113.9", "192.0.2.10", "fe80::1", "198.51.100.23", "100.64.0.1"}
	w := x.expect(t, http.MethodPost, "/api/v1/geography/lookup", map[string]any{"addresses": addrs}, admin, http.StatusOK)
	matchesSchema(t, "GeoLookupResult", w.Body.Bytes())
	res := decodeAs[gen.GeoLookupResult](t, w)
	if len(res.Items) != len(addrs) {
		t.Fatalf("items = %s", w.Body)
	}
	want := []struct {
		kind, country, city string
		coords              bool
	}{
		{"public", "DE", "Berlin", true},
		{"public", "FR", "", false},
		{"private", "", "", false},
		{"private", "", "", false},
		{"unknown", "", "", false},
		{"public", "DE", "Berlin", true},
		{"private", "", "", false},
		{"private", "", "", false}, // configured internal range (#207)
		{"private", "", "", false}, // CGNAT
	}
	for i, it := range res.Items {
		c := want[i]
		country, _ := it.CountryCode.Get()
		city, _ := it.City.Get()
		if it.Address != canonical[i] || string(it.Kind) != c.kind || country != c.country || city != c.city ||
			it.Latitude.IsNull() == c.coords || it.Longitude.IsNull() == c.coords {
			t.Errorf("item %d = %+v, want %+v", i, it, c)
		}
	}
	// Fixed private ranges never reach the source; the configured range
	// is the source's to classify.
	if g.lookups != 5 {
		t.Fatalf("lookups = %d, want 5", g.lookups)
	}

	for name, c := range map[string]struct {
		body  any
		code  int
		field string
	}{
		"none":          {map[string]any{"addresses": []string{}}, http.StatusUnprocessableEntity, "addresses"},
		"too many":      {map[string]any{"addresses": strings.Split(strings.Repeat("192.0.2.1,", 101), ",")[:101]}, http.StatusUnprocessableEntity, "addresses"},
		"with a port":   {map[string]any{"addresses": []string{"192.0.2.1", "192.0.2.1:80"}}, http.StatusUnprocessableEntity, "addresses[1]"},
		"with a zone":   {map[string]any{"addresses": []string{"fe80::1%eth0"}}, http.StatusUnprocessableEntity, "addresses[0]"},
		"not an IP":     {map[string]any{"addresses": []string{"abc"}}, http.StatusUnprocessableEntity, "addresses[0]"},
		"unknown field": {map[string]any{"addresses": []string{"192.0.2.1"}, "extra": true}, http.StatusBadRequest, ""},
	} {
		w := x.expect(t, http.MethodPost, "/api/v1/geography/lookup", c.body, admin, c.code)
		if e := decodeErrorBody(t, w.Body.Bytes()); c.field != "" && (e.Details == nil || (*e.Details)["field"] != c.field) {
			t.Errorf("%s: %s, want field %q", name, w.Body, c.field)
		}
	}
}
