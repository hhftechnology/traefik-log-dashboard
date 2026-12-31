package config

import (
	"strings"
	"testing"
	"time"
)

// TestRetentionEnv: the retention variables take whole days or Go
// durations, stay within their bounds, and with the defaults in place of
// unset ones keep minute rows no longer than hour rows and hour rows no
// longer than day rows. Unset means not fixed.
func TestRetentionEnv(t *testing.T) {
	c, err := Load(env(nil))
	if err != nil || c.Retention() != (RetentionSettings{}) {
		t.Fatalf("unset = %+v %v", c.Retention(), err)
	}
	c, err = Load(env(map[string]string{"DASHBOARD_RETENTION_MINUTE": "36h", "DASHBOARD_RETENTION_DAY": "400d"}))
	if err != nil || c.Retention() != (RetentionSettings{Minute: 36 * time.Hour, Day: 400 * 24 * time.Hour}) {
		t.Fatalf("set = %+v %v", c.Retention(), err)
	}
	// The alert history retention stands apart from the levels' order
	// (T13.4): 1,000 days of alerts beside 100 days of day rows is fine.
	c, err = Load(env(map[string]string{"DASHBOARD_RETENTION_ALERT_HISTORY": "1000d", "DASHBOARD_RETENTION_DAY": "100d"}))
	if err != nil || c.Retention().AlertHistory != 1000*24*time.Hour {
		t.Fatalf("alert history = %+v %v", c.Retention(), err)
	}
	for name, vars := range map[string]map[string]string{
		"not a duration":         {"DASHBOARD_RETENTION_HOUR": "a week"},
		"minute too short":       {"DASHBOARD_RETENTION_MINUTE": "30m"},
		"day too long":           {"DASHBOARD_RETENTION_DAY": "3651d"},
		"zero days":              {"DASHBOARD_RETENTION_DAY": "0d"},
		"minute over default hr": {"DASHBOARD_RETENTION_MINUTE": "91d"},
		"hour over day":          {"DASHBOARD_RETENTION_HOUR": "200d", "DASHBOARD_RETENTION_DAY": "100d"},
		"default hour over day":  {"DASHBOARD_RETENTION_DAY": "30d"},
		"history too short":      {"DASHBOARD_RETENTION_ALERT_HISTORY": "12h"},
		"history too long":       {"DASHBOARD_RETENTION_ALERT_HISTORY": "3651d"},
	} {
		if _, err := Load(env(vars)); err == nil || !strings.Contains(err.Error(), "DASHBOARD_RETENTION_") {
			t.Errorf("%s: %v, want an error naming the variable", name, err)
		}
	}
}

// TestAuditRetentionEnv: the audit log keeps events 365 days unless
// DASHBOARD_AUDIT_RETENTION says otherwise, from one day to ten years.
func TestAuditRetentionEnv(t *testing.T) {
	c, err := Load(env(nil))
	if err != nil || c.AuditRetention() != 365*24*time.Hour {
		t.Fatalf("unset = %v %v", c.AuditRetention(), err)
	}
	c, err = Load(env(map[string]string{"DASHBOARD_AUDIT_RETENTION": "90d"}))
	if err != nil || c.AuditRetention() != 90*24*time.Hour {
		t.Fatalf("90d = %v %v", c.AuditRetention(), err)
	}
	for _, v := range []string{"12h", "3651d", "forever"} {
		if _, err := Load(env(map[string]string{"DASHBOARD_AUDIT_RETENTION": v})); err == nil ||
			!strings.Contains(err.Error(), "DASHBOARD_AUDIT_RETENTION") {
			t.Errorf("%s: %v, want an error naming the variable", v, err)
		}
	}
}
