package config

import (
	"strings"
	"testing"
)

// TestDistinctListenVariables: one environment file can hold both
// services' listen settings, so the dashboard takes its own and never the
// agent's or a shared PORT (#217, #65, discussion #66).
func TestDistinctListenVariables(t *testing.T) {
	c, err := Load(env(map[string]string{
		"DASHBOARD_LISTEN_ADDR":             ":3000",
		"TRAEFIK_LOG_DASHBOARD_LISTEN_ADDR": ":5000",
		"PORT":                              "5000",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if c.ListenAddr() != ":3000" {
		t.Fatalf("ListenAddr = %q, want :3000", c.ListenAddr())
	}
	for _, w := range c.Warnings() {
		if strings.Contains(w, "PORT") {
			t.Fatalf("warning %q while DASHBOARD_LISTEN_ADDR is set", w)
		}
	}
}

// TestPortFallbackWarns: PORT alone still works, with a warning naming the
// replacement; nothing set gives :3000 without one.
func TestPortFallbackWarns(t *testing.T) {
	c, err := Load(env(map[string]string{"PORT": "3030"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.ListenAddr() != ":3030" {
		t.Fatalf("ListenAddr = %q, want :3030", c.ListenAddr())
	}
	w := c.Warnings()
	if len(w) != 1 || !strings.Contains(w[0], "DASHBOARD_LISTEN_ADDR=:3030") {
		t.Fatalf("warnings %q, want one naming DASHBOARD_LISTEN_ADDR", w)
	}

	c, err = Load(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.ListenAddr() != ":3000" || len(c.Warnings()) != 0 {
		t.Fatalf("default: %q %q", c.ListenAddr(), c.Warnings())
	}
}
