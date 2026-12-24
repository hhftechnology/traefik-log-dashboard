package config

import (
	"fmt"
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
		"not a boolean":   {"GEOIP_LOOKUP_ENABLED": "sometimes"},
		"reload too fast": {"DASHBOARD_GEOIP_RELOAD_INTERVAL": "1s"},
		"reload too slow": {"DASHBOARD_GEOIP_RELOAD_INTERVAL": "48h"},
	} {
		if _, err := Load(env(vars)); err == nil || !strings.Contains(err.Error(), "GEOIP") {
			t.Errorf("%s: %v, want an error naming the variable", name, err)
		}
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
