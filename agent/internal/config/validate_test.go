package config

import (
	"strings"
	"testing"
)

func TestValidateNamesTheSetting(t *testing.T) {
	for _, tc := range []struct {
		set  func(*Config)
		want string
	}{
		{func(c *Config) { c.StreamBatchLines = 0 }, "StreamBatchLines"},
		{func(c *Config) { c.StreamFlushIntervalMS = 0 }, "StreamFlushIntervalMS"},
		{func(c *Config) { c.StreamMaxClients = 0 }, "StreamMaxClients"},
		{func(c *Config) { c.StreamMaxDurationSec = -1 }, "StreamMaxDurationSec"},
		{func(c *Config) { c.MonitorInterval = 0 }, "MonitorInterval"},
		{func(c *Config) { c.RateLimitRPM = -1 }, "RateLimitRPM"},
		{func(c *Config) { c.DiskPaths = make([]string, MaxDiskPaths+1) }, "at most 16"},
		{func(c *Config) { c.DiskPaths = []string{"relative"} }, "absolute paths"},
	} {
		c := Load()
		if err := c.Validate(); err != nil {
			t.Fatalf("defaults: %v", err)
		}
		tc.set(c)
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("got %v, want an error naming %s", err, tc.want)
		}
	}
}

func TestEnvInt(t *testing.T) {
	t.Setenv("AGENT_TEST_INT", "12")
	if got := getEnvInt("AGENT_TEST_INT", 3); got != 12 {
		t.Errorf("got %d, want 12", got)
	}
	t.Setenv("AGENT_TEST_INT", "twelve")
	if got := getEnvInt("AGENT_TEST_INT", 3); got != 3 {
		t.Errorf("got %d, want the default", got)
	}
}

func TestReportDiskPathsOfADirectory(t *testing.T) {
	dir := t.TempDir()
	c := &Config{AccessPath: dir, StateDir: dir}
	if got := c.ReportDiskPaths(); len(got) != 1 || got[0] != dir {
		t.Errorf("paths %v, want %s once", got, dir)
	}
}
