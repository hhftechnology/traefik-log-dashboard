package config

import (
	"fmt"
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
	if g := c.GeoIP(); err != nil || !g.Enabled || g.LocalDBPath != "" || g.ReloadInterval != time.Minute ||
		!g.Breakdown || g.Cities {
		t.Fatalf("unset = %+v %v", g, err)
	}
	c, err = Load(env(map[string]string{"DASHBOARD_GEO_BREAKDOWN": "false", "DASHBOARD_GEO_CITIES": "true"}))
	if g := c.GeoIP(); err != nil || g.Breakdown || !g.Cities {
		t.Fatalf("breakdown and cities = %+v %v", g, err)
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

// TestGeoIPProvidersOffByDefault: no remote provider is configured unless
// one is named. InternetData and IP2Location are used only when listed;
// v3's provider URLs still work, each read by the adapter its host needs.
func TestGeoIPProvidersOffByDefault(t *testing.T) {
	c, err := Load(env(nil))
	g := c.GeoIP()
	if err != nil || len(g.Providers) != 0 || g.LookupTimeout != 3500*time.Millisecond ||
		g.LookupConcurrency != 10 || g.MaxRemoteLookups != 256 {
		t.Fatalf("unset = %+v %v", g, err)
	}
	for name, tc := range map[string]struct {
		vars map[string]string
		want []GeoIPProvider
	}{
		"v4 list": {map[string]string{"DASHBOARD_GEOIP_PROVIDERS": "ipwhois, internetdata=https://geo.example.net/"},
			[]GeoIPProvider{{Kind: "ipwhois"}, {Kind: "internetdata", BaseURL: "https://geo.example.net/"}}},
		"none wins over v3": {map[string]string{"DASHBOARD_GEOIP_PROVIDERS": "none", "GEOIP_PROVIDER_URLS": "https://ipwho.is"}, nil},
		"v3 base URL":       {map[string]string{"GEOIP_PROVIDER_BASE_URL": "https://ipwho.is"}, []GeoIPProvider{{Kind: "ipwhois", BaseURL: "https://ipwho.is"}}},
		"v3 list by host": {map[string]string{"GEOIP_PROVIDER_URLS": "https://ipwho.is,https://ipwho.is,http://ip-api.com/json,https://api.internetdata.io,https://api.ip2location.io"},
			[]GeoIPProvider{{Kind: "ipwhois", BaseURL: "https://ipwho.is"}, {Kind: "ipwhois", BaseURL: "http://ip-api.com/json"},
				{Kind: "internetdata", BaseURL: "https://api.internetdata.io"}, {Kind: "ip2location", BaseURL: "https://api.ip2location.io"}}},
		"keyed ip2location": {map[string]string{"DASHBOARD_GEOIP_PROVIDERS": "ip2location", "DASHBOARD_GEOIP_IP2LOCATION_KEY_FILE": "/run/secrets/ip2location"},
			[]GeoIPProvider{{Kind: "ip2location", KeyFile: "/run/secrets/ip2location"}}},
	} {
		c, err := Load(env(tc.vars))
		if got := c.GeoIP().Providers; err != nil || fmt.Sprint(got) != fmt.Sprint(tc.want) {
			t.Errorf("%s = %+v %v, want %+v", name, got, err, tc.want)
		}
	}
	c, err = Load(env(map[string]string{"DASHBOARD_GEOIP_LOOKUP_TIMEOUT": "2s", "GEOIP_LOOKUP_TIMEOUT_MS": "900",
		"GEOIP_LOOKUP_CONCURRENCY": "4", "DASHBOARD_GEOIP_LOOKUP_MAX_IPS": "50"}))
	if g := c.GeoIP(); err != nil || g.LookupTimeout != 2*time.Second || g.LookupConcurrency != 4 || g.MaxRemoteLookups != 50 {
		t.Fatalf("limits = %+v %v", g, err)
	}
	c, _ = Load(env(map[string]string{"GEOIP_LOOKUP_TIMEOUT_MS": "900"}))
	if g := c.GeoIP(); g.LookupTimeout != 900*time.Millisecond {
		t.Fatalf("v3 timeout = %s", g.LookupTimeout)
	}
	for name, vars := range map[string]map[string]string{
		"unknown kind":         {"DASHBOARD_GEOIP_PROVIDERS": "ipwhois,maxmind-web"},
		"bad address":          {"DASHBOARD_GEOIP_PROVIDERS": "ipwhois=ftp://example.net"},
		"v3 bad address":       {"GEOIP_PROVIDER_URLS": "ipwho.is"},
		"relative key file":    {"DASHBOARD_GEOIP_PROVIDERS": "ip2location", "DASHBOARD_GEOIP_IP2LOCATION_KEY_FILE": "key.txt"},
		"key without the kind": {"DASHBOARD_GEOIP_PROVIDERS": "ipwhois", "DASHBOARD_GEOIP_IP2LOCATION_KEY_FILE": "/run/secrets/k"},
		"timeout too short":    {"DASHBOARD_GEOIP_LOOKUP_TIMEOUT": "100ms"},
		"v3 timeout too long":  {"GEOIP_LOOKUP_TIMEOUT_MS": "20000"},
		"concurrency":          {"GEOIP_LOOKUP_CONCURRENCY": "0"},
		"max IPs":              {"DASHBOARD_GEOIP_LOOKUP_MAX_IPS": "5000"},
	} {
		if _, err := Load(env(vars)); err == nil || !strings.Contains(err.Error(), "GEOIP") {
			t.Errorf("%s: %v, want an error naming the variable", name, err)
		}
	}
}
