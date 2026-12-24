package config

import (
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
