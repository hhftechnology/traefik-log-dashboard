package postgres

import (
	"strings"
	"testing"
	"time"
)

func noEnv(string) string { return "" }

func TestTransportSecurityDefault(t *testing.T) {
	for _, tc := range []struct {
		name, url, env, want string
		tls                  bool
	}{
		{"url without mode", "postgres://u:p@db.example:5432/tld", "", "verify-full", true},
		{"url with query", "postgres://u:p@db.example/tld?application_name=x", "", "verify-full", true},
		{"keyword without mode", "host=db.example user=u password=p dbname=tld", "", "verify-full", true},
		{"url states disable", "postgres://u:p@db.example/tld?sslmode=disable", "", "disable", false},
		{"url states require", "postgresql://u:p@db.example/tld?sslmode=require", "", "require", true},
		{"url ssl=true", "postgres://u:p@db.example/tld?ssl=true", "", "require", true},
		{"keyword states mode", "host=db.example sslmode='verify-ca' dbname=tld", "", "verify-ca", true},
		{"PGSSLMODE", "postgres://u:p@db.example/tld", "disable", "disable", false},
		{"url wins over PGSSLMODE", "postgres://u:p@db.example/tld?sslmode=require", "disable", "require", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			getenv := func(k string) string {
				if k == "PGSSLMODE" {
					return tc.env
				}
				return ""
			}
			cfg, mode, err := poolConfig(Options{URL: tc.url, Schema: "public", Getenv: getenv})
			if err != nil {
				t.Fatal(err)
			}
			if mode != tc.want {
				t.Fatalf("mode = %q, want %q", mode, tc.want)
			}
			if hasTLS := cfg.ConnConfig.TLSConfig != nil; hasTLS != tc.tls {
				t.Fatalf("TLS = %v, want %v", hasTLS, tc.tls)
			}
			if tc.want == "verify-full" && (cfg.ConnConfig.TLSConfig.InsecureSkipVerify || len(cfg.ConnConfig.Fallbacks) != 0) {
				t.Fatal("verify-full allows an unverified or plain connection")
			}
		})
	}
}

func TestPoolSettings(t *testing.T) {
	cfg, _, err := poolConfig(Options{
		URL: "postgres://u:p@db/tld?sslmode=disable", Schema: "tld_v4", MaxConns: 3,
		ConnectTimeout: 4 * time.Second, StatementTimeout: 1500 * time.Millisecond, Getenv: noEnv,
	})
	if err != nil {
		t.Fatal(err)
	}
	rp := cfg.ConnConfig.RuntimeParams
	if cfg.MaxConns != 3 || cfg.ConnConfig.ConnectTimeout != 4*time.Second ||
		rp["statement_timeout"] != "1500" || rp["search_path"] != `"tld_v4"` || rp["timezone"] != "UTC" {
		t.Fatalf("pool = %d conns, %s connect, params %v", cfg.MaxConns, cfg.ConnConfig.ConnectTimeout, rp)
	}
}

func TestBadURLErrorHidesURL(t *testing.T) {
	const url = "postgres://u:secret-value@db:notaport/tld"
	_, _, err := poolConfig(Options{URL: url, Schema: "public", Getenv: noEnv})
	if err == nil {
		t.Fatal("bad URL accepted")
	}
	if strings.Contains(err.Error(), "secret-value") {
		t.Fatalf("error holds the URL: %v", err)
	}
}

func TestValidSchema(t *testing.T) {
	for name, want := range map[string]bool{
		"public": true, "tld_v4": true, "_x": true,
		"": false, "Public": false, "1abc": false, "pg_temp": false, "a-b": false, `a"b`: false,
		strings.Repeat("a", 63): true, strings.Repeat("a", 64): false,
	} {
		if got := ValidSchema(name); got != want {
			t.Errorf("ValidSchema(%q) = %v, want %v", name, got, want)
		}
	}
}
