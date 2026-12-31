package config

import (
	"strings"
	"testing"
)

func TestProxySettings(t *testing.T) {
	c, err := Load(env(map[string]string{}))
	if err != nil {
		t.Fatal(err)
	}
	if p := c.Proxy(); p.Trusted.Len() != 0 || p.ForwardedUserHeader != "" {
		t.Fatalf("defaults %+v: no proxy is trusted unless configured", p)
	}
	c, err = Load(env(map[string]string{
		"DASHBOARD_TRUSTED_PROXIES":       "172.16.0.0/12, 10.0.0.5",
		"DASHBOARD_FORWARDED_USER_HEADER": "remote-user",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if p := c.Proxy(); p.Trusted.Len() != 2 || p.ForwardedUserHeader != "Remote-User" {
		t.Fatalf("got %+v", p)
	}
	for name, m := range map[string]map[string]string{
		"bad range":            {"DASHBOARD_TRUSTED_PROXIES": "10.0.0.0/8,nope"},
		"header without trust": {"DASHBOARD_FORWARDED_USER_HEADER": "Remote-User"},
		"credential header":    {"DASHBOARD_TRUSTED_PROXIES": "10.0.0.0/8", "DASHBOARD_FORWARDED_USER_HEADER": "Authorization"},
		"pangolin header":      {"DASHBOARD_TRUSTED_PROXIES": "10.0.0.0/8", "DASHBOARD_FORWARDED_USER_HEADER": "P-Access-Token"},
	} {
		_, err := Load(env(m))
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		var key string
		for k := range m {
			if strings.Contains(err.Error(), k) {
				key = k
			}
		}
		if key == "" {
			t.Errorf("%s: error %v names no variable", name, err)
		}
	}
}
