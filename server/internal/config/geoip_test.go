package config

import (
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestGeoIPEnv: lookups are on with no local file by default, the v3
// names still work, the v4 names win, and a path is never checked here:
// a missing file is the resolver's to report, not a reason to stop.
func TestGeoIPEnv(t *testing.T) {
	c, err := Load(env(nil))
	if g := c.GeoIP(); err != nil || !g.Enabled || g.LocalDBPath != "" || g.ReloadInterval != time.Minute {
		t.Fatalf("unset = %+v %v", g, err)
	}
	c, err = Load(env(map[string]string{"GEOIP_LOOKUP_ENABLED": "false", "GEOIP_LOCAL_DB_PATH": " /geoip/missing.mmdb "}))
	if g := c.GeoIP(); err != nil || g.Enabled || g.LocalDBPath != "/geoip/missing.mmdb" {
		t.Fatalf("v3 names = %+v %v", g, err)
	}
	c, err = Load(env(map[string]string{
		"GEOIP_LOCAL_DB_PATH": "/old.mmdb", "DASHBOARD_GEOIP_LOCAL_DB_PATH": "/new.mmdb",
		"GEOIP_LOOKUP_ENABLED": "false", "DASHBOARD_GEOIP_ENABLED": "true",
		"DASHBOARD_GEOIP_RELOAD_INTERVAL": "5m",
	}))
	if g := c.GeoIP(); err != nil || !g.Enabled || g.LocalDBPath != "/new.mmdb" || g.ReloadInterval != 5*time.Minute {
		t.Fatalf("v4 names = %+v %v", g, err)
	}
	for name, vars := range map[string]map[string]string{
		"bad internal range": {"DASHBOARD_GEOIP_INTERNAL_CIDRS": "198.51.100.0/24,example.test"},
		"cache too small":    {"DASHBOARD_GEOIP_CACHE_MAX_ENTRIES": "10"},
		"v3 TTL too short":   {"GEOIP_UNKNOWN_CACHE_TTL_MS": "10"},
		"v4 TTL too long":    {"DASHBOARD_GEOIP_CACHE_TTL": "48h"},
		"not a boolean":      {"GEOIP_LOOKUP_ENABLED": "sometimes"},
		"reload too fast":    {"DASHBOARD_GEOIP_RELOAD_INTERVAL": "1s"},
		"reload too slow":    {"DASHBOARD_GEOIP_RELOAD_INTERVAL": "48h"},
	} {
		if _, err := Load(env(vars)); err == nil || !strings.Contains(err.Error(), "GEOIP") {
			t.Errorf("%s: %v, want an error naming the variable", name, err)
		}
	}
}

// TestGeoIPCacheEnv: v3 defaults, v3 names in milliseconds, v4 names as
// durations, and internal ranges from either name.
func TestGeoIPCacheEnv(t *testing.T) {
	c, err := Load(env(nil))
	if g := c.GeoIP(); err != nil || g.CacheTTL != time.Hour || g.UnknownCacheTTL != 5*time.Minute ||
		g.CacheMaxEntries != 10000 || len(g.InternalRanges) != 0 {
		t.Fatalf("defaults = %+v %v", g, err)
	}
	c, err = Load(env(map[string]string{
		"GEOIP_LOOKUP_CACHE_TTL_MS": "120000", "GEOIP_UNKNOWN_CACHE_TTL_MS": "30000",
		"GEOIP_LOOKUP_CACHE_MAX_ENTRIES": "500", "GEOIP_INTERNAL_CIDRS": "198.51.100.0/24, 2001:db8:ffff::/48",
	}))
	want := []netip.Prefix{netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("2001:db8:ffff::/48")}
	if g := c.GeoIP(); err != nil || g.CacheTTL != 2*time.Minute || g.UnknownCacheTTL != 30*time.Second ||
		g.CacheMaxEntries != 500 || !slices.Equal(g.InternalRanges, want) {
		t.Fatalf("v3 names = %+v %v", g, err)
	}
	c, err = Load(env(map[string]string{
		"GEOIP_UNKNOWN_CACHE_TTL_MS": "30000", "DASHBOARD_GEOIP_UNKNOWN_CACHE_TTL": "2m",
		"DASHBOARD_GEOIP_CACHE_MAX_ENTRIES": "200000", "DASHBOARD_GEOIP_INTERNAL_CIDRS": "203.0.113.9",
	}))
	if g := c.GeoIP(); err != nil || g.UnknownCacheTTL != 2*time.Minute || g.CacheMaxEntries != 200000 ||
		len(g.InternalRanges) != 1 || g.InternalRanges[0].String() != "203.0.113.9/32" {
		t.Fatalf("v4 names = %+v %v", g, err)
	}
	// The getter hands out a copy.
	g := c.GeoIP()
	g.InternalRanges[0] = netip.MustParsePrefix("10.0.0.0/8")
	if c.GeoIP().InternalRanges[0].String() != "203.0.113.9/32" {
		t.Fatal("GeoIP shares its ranges")
	}
}
