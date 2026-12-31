package config

import (
	"strings"
	"testing"
)

// TestDistinctListenVariables: one environment file can hold both
// services' listen settings, so the agent takes its own and never the
// dashboard's or a shared PORT (#217, #65, discussion #66).
func TestDistinctListenVariables(t *testing.T) {
	t.Setenv("DASHBOARD_LISTEN_ADDR", ":3000")
	t.Setenv(ListenAddrVar, ":5000")
	t.Setenv("PORT", "3000")
	c := Load()
	if c.ListenAddr != ":5000" {
		t.Fatalf("ListenAddr = %q, want :5000", c.ListenAddr)
	}
	if len(c.Warnings) != 0 {
		t.Fatalf("warnings %q, want none while the agent's own setting is set", c.Warnings)
	}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
}

// TestPortFallbackWarns: PORT alone still works, with a warning naming
// the replacement; nothing set gives :5000 without one.
func TestPortFallbackWarns(t *testing.T) {
	t.Setenv(ListenAddrVar, "")
	t.Setenv("PORT", "5050")
	c := Load()
	if c.ListenAddr != ":5050" {
		t.Fatalf("ListenAddr = %q, want :5050", c.ListenAddr)
	}
	if len(c.Warnings) != 1 || !strings.Contains(c.Warnings[0], ListenAddrVar+"=:5050") {
		t.Fatalf("warnings %q, want one naming %s", c.Warnings, ListenAddrVar)
	}

	t.Setenv("PORT", "")
	c = Load()
	if c.ListenAddr != DefaultListenAddr || len(c.Warnings) != 0 {
		t.Fatalf("default: %q %q", c.ListenAddr, c.Warnings)
	}
}

func TestListenAddrInvalid(t *testing.T) {
	for _, tc := range []struct{ addr, port, want string }{
		{"5000", "", ListenAddrVar},
		{":99999", "", ListenAddrVar},
		{"", "http", "PORT must be"},
	} {
		t.Setenv(ListenAddrVar, tc.addr)
		t.Setenv("PORT", tc.port)
		err := Load().Validate()
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q/%q: err = %v, want one naming %s", tc.addr, tc.port, err, tc.want)
		}
	}
}
