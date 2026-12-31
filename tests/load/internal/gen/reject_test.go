package gen

import (
	"context"
	"strings"
	"testing"
)

func TestNormalizeRefusesBadConfig(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  func(*Config)
		want string
	}{
		{"agents", func(c *Config) { c.Agents = 0 }, "agents must be positive"},
		{"rps", func(c *Config) { c.RPS = 0 }, "rps must be positive"},
		{"duration", func(c *Config) { c.Duration = 0 }, "duration must be positive"},
		{"run id", func(c *Config) { c.RunID = "Run 1" }, "may hold only a-z and 0-9"},
		{"skew needs two agents", func(c *Config) { c.Agents, c.Distribution = 1, "skewed" }, "at least 2 agents"},
		{"distribution", func(c *Config) { c.Distribution = "random" }, `unknown distribution "random"`},
		{"format", func(c *Config) { c.Format = "xml" }, `unknown format "xml"`},
		{"permille", func(c *Config) { c.LatePermille = 1001 }, "permille values must be 0 to 1000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := testConfig()
			tc.set(&cfg)
			if err := cfg.Normalize(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Normalize gave %v, want an error containing %q", err, tc.want)
			}
			if _, err := Run(context.Background(), cfg, Options{Dir: t.TempDir()}); err == nil {
				t.Fatal("Run accepted the same config")
			}
		})
	}
}
