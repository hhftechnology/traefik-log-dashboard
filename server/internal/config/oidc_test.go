package config

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

func TestOIDCSettings(t *testing.T) {
	t.Run("off by default", func(t *testing.T) {
		c, err := Load(env(nil))
		if err != nil {
			t.Fatal(err)
		}
		if c.OIDC().Enabled() {
			t.Fatalf("OIDC = %+v, want off", c.OIDC())
		}
	})
	t.Run("full", func(t *testing.T) {
		c, err := Load(env(map[string]string{
			"DASHBOARD_BASE_PATH":               "/logs",
			"DASHBOARD_OIDC_ISSUER":             "https://id.example.test/realms/main/",
			"DASHBOARD_OIDC_CLIENT_ID":          "dashboard",
			"DASHBOARD_OIDC_CLIENT_SECRET_FILE": "/run/secrets/oidc-client-secret",
			"DASHBOARD_OIDC_SCOPES":             "openid, profile, groups",
			"DASHBOARD_OIDC_GROUPS_CLAIM":       "roles",
			"DASHBOARD_OIDC_ROLE_MAP":           "ops=operator, dashboard-admins=admin",
			"DASHBOARD_OIDC_AUTO_CREATE":        "true",
			"DASHBOARD_PUBLIC_URL":              "https://dashboard.example.test/logs/",
			"DASHBOARD_OIDC_MOBILE_REDIRECTS":   "com.example.dashboard:/oauth/callback, https://dashboard.example.test/app/callback",
		}))
		if err != nil {
			t.Fatal(err)
		}
		o := c.OIDC()
		if !o.Enabled() || o.Issuer != "https://id.example.test/realms/main" || o.ClientID != "dashboard" ||
			o.ClientSecretFile != "/run/secrets/oidc-client-secret" || !slices.Equal(o.Scopes, []string{"openid", "profile", "groups"}) ||
			o.GroupsClaim != "roles" || !o.AutoCreate || o.PublicURL != "https://dashboard.example.test/logs" ||
			!maps.Equal(o.RoleMap, map[string]string{"ops": "operator", "dashboard-admins": "admin"}) || len(o.MobileRedirects) != 2 {
			t.Fatalf("OIDC = %+v", o)
		}
		if got := o.CallbackURL(); got != "https://dashboard.example.test/logs/api/v1/auth/oidc/callback" {
			t.Fatalf("callback = %s", got)
		}
		// The getter returns copies.
		o.RoleMap["x"] = "admin"
		if _, ok := c.OIDC().RoleMap["x"]; ok {
			t.Fatal("OIDC() shares its role map")
		}
	})
	t.Run("defaults", func(t *testing.T) {
		c, err := Load(env(map[string]string{
			"DASHBOARD_OIDC_ISSUER": "https://id.example.test", "DASHBOARD_OIDC_CLIENT_ID": "dashboard",
			"DASHBOARD_PUBLIC_URL": "https://dashboard.example.test",
		}))
		if err != nil {
			t.Fatal(err)
		}
		o := c.OIDC()
		if !slices.Equal(o.Scopes, []string{"openid", "profile", "email"}) || o.GroupsClaim != "groups" || o.AutoCreate ||
			len(o.RoleMap) != 0 || o.ClientSecretFile != "" {
			t.Fatalf("OIDC defaults = %+v", o)
		}
	})
	for name, c := range map[string]struct {
		env  map[string]string
		want []string
	}{
		"settings without an issuer": {
			map[string]string{"DASHBOARD_OIDC_CLIENT_ID": "dashboard", "DASHBOARD_OIDC_AUTO_CREATE": "true"},
			[]string{"DASHBOARD_OIDC_CLIENT_ID", "DASHBOARD_OIDC_AUTO_CREATE"},
		},
		"issuer alone": {
			map[string]string{"DASHBOARD_OIDC_ISSUER": "https://id.example.test"},
			[]string{"set DASHBOARD_OIDC_CLIENT_ID", "DASHBOARD_PUBLIC_URL"},
		},
		"bad values": {
			map[string]string{
				"DASHBOARD_OIDC_ISSUER": "id.example.test", "DASHBOARD_OIDC_CLIENT_ID": "dashboard",
				"DASHBOARD_OIDC_CLIENT_SECRET_FILE": "secret.txt", "DASHBOARD_OIDC_ROLE_MAP": "ops=root",
				"DASHBOARD_PUBLIC_URL":            "https://dashboard.example.test/other",
				"DASHBOARD_OIDC_MOBILE_REDIRECTS": "myapp://callback",
			},
			[]string{"DASHBOARD_OIDC_ISSUER", "DASHBOARD_OIDC_CLIENT_SECRET_FILE", "DASHBOARD_OIDC_ROLE_MAP",
				"DASHBOARD_PUBLIC_URL", "DASHBOARD_OIDC_MOBILE_REDIRECTS"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Load(env(c.env))
			if err == nil {
				t.Fatal("Load accepted the settings")
			}
			for _, w := range c.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error lacks %q: %v", w, err)
				}
			}
		})
	}
}
