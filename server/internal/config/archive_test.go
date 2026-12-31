package config

import (
	"strings"
	"testing"
	"time"
)

// TestArchiveEnv: the archive variables are unset (not fixed) by default,
// take a boolean, a duration of 1 hour to 7 days and a size of 16 MiB to
// 1 TiB, and a bad value names its variable.
func TestArchiveEnv(t *testing.T) {
	c, err := Load(env(nil))
	if err != nil || c.Archive().Enabled != nil || c.Archive().MaxAge != 0 || c.Archive().MaxBytes != 0 {
		t.Fatalf("unset = %+v %v", c.Archive(), err)
	}
	c, err = Load(env(map[string]string{"DASHBOARD_ARCHIVE_ENABLED": "false", "DASHBOARD_ARCHIVE_MAX_AGE": "2d",
		"DASHBOARD_ARCHIVE_MAX_BYTES": "512MiB"}))
	a := c.Archive()
	if err != nil || a.Enabled == nil || *a.Enabled || a.MaxAge != 48*time.Hour || a.MaxBytes != 512<<20 {
		t.Fatalf("set = %+v %v", a, err)
	}
	if c, err = Load(env(map[string]string{"DASHBOARD_ARCHIVE_ENABLED": "on", "DASHBOARD_ARCHIVE_MAX_BYTES": "20000000"})); err != nil ||
		!*c.Archive().Enabled || c.Archive().MaxBytes != 20_000_000 {
		t.Fatalf("on = %+v %v", c.Archive(), err)
	}
	for name, vars := range map[string]map[string]string{
		"not a boolean":   {"DASHBOARD_ARCHIVE_ENABLED": "maybe"},
		"age over 7 days": {"DASHBOARD_ARCHIVE_MAX_AGE": "8d"},
		"age under 1 h":   {"DASHBOARD_ARCHIVE_MAX_AGE": "30m"},
		"size too small":  {"DASHBOARD_ARCHIVE_MAX_BYTES": "1MiB"},
		"size too big":    {"DASHBOARD_ARCHIVE_MAX_BYTES": "2TiB"},
		"not a size":      {"DASHBOARD_ARCHIVE_MAX_BYTES": "lots"},
	} {
		if _, err := Load(env(vars)); err == nil || !strings.Contains(err.Error(), "DASHBOARD_ARCHIVE_") {
			t.Errorf("%s: %v, want an error naming the variable", name, err)
		}
	}
}
