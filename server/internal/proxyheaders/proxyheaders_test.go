package proxyheaders

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	tr, err := Parse(" 10.0.0.0/8, 192.0.2.7 ,fd00::/8,, ::ffff:198.51.100.1 ")
	if err != nil || tr.Len() != 4 {
		t.Fatalf("got %d ranges, %v", tr.Len(), err)
	}
	for _, bad := range []string{"10.0.0.0/33", "not-an-ip", "fe80::1%eth0"} {
		if _, err := Parse(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if z, _ := Parse(""); z.Len() != 0 {
		t.Fatal("empty list trusts something")
	}
}

func TestClient(t *testing.T) {
	tr := MustParse("10.0.0.0/8,192.0.2.10,fd00::/8")
	cases := []struct {
		name, peer string
		xff        []string
		want       string
	}{
		{"no trusted proxy: peer", "203.0.113.1:1", []string{"198.51.100.1"}, "203.0.113.1"},
		{"trusted, one hop", "10.0.0.2:1", []string{"198.51.100.1"}, "198.51.100.1"},
		{"client-written left entry skipped", "10.0.0.2:1", []string{"1.2.3.4, 198.51.100.1"}, "198.51.100.1"},
		{"several headers and trusted hops", "10.0.0.2:1", []string{"198.51.100.1, 192.0.2.10", "10.9.9.9"}, "198.51.100.1"},
		{"every hop trusted", "10.0.0.2:1", []string{"10.1.1.1"}, "10.1.1.1"},
		{"no header", "10.0.0.2:1", nil, "10.0.0.2"},
		{"garbage stops at the last readable hop", "10.0.0.2:1", []string{"198.51.100.1, junk, 10.3.3.3"}, "10.3.3.3"},
		{"ipv6 peer, mapped client", "[fd00::1]:1", []string{"::ffff:198.51.100.9"}, "198.51.100.9"},
	}
	for _, c := range cases {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = c.peer
		for _, v := range c.xff {
			req.Header.Add("X-Forwarded-For", v)
		}
		got, ok := tr.Client(req)
		if !ok || got.String() != c.want {
			t.Errorf("%s: got %v, want %s", c.name, got, c.want)
		}
	}
	var none Trusted
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "10.0.0.2:1"
	req.Header.Set("X-Forwarded-For", "198.51.100.1")
	if got, _ := none.Client(req); got.String() != "10.0.0.2" {
		t.Fatalf("zero Trusted read X-Forwarded-For: %v", got)
	}
}

func TestResolveAndClientFrom(t *testing.T) {
	var seen string
	h := Resolve(MustParse("10.0.0.0/8"), http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		a, _ := ClientFrom(r)
		seen = a.String()
	}))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "10.0.0.2:1"
	req.Header.Set("X-Forwarded-For", "198.51.100.4")
	h.ServeHTTP(httptest.NewRecorder(), req)
	if seen != "198.51.100.4" {
		t.Fatalf("ClientFrom = %s", seen)
	}
	plain := httptest.NewRequest(http.MethodGet, "/", nil)
	plain.RemoteAddr = "203.0.113.8:9"
	if a, ok := ClientFrom(plain); !ok || a.String() != "203.0.113.8" {
		t.Fatalf("outside Resolve: %v %v", a, ok)
	}
}

func TestForwardedUserIgnoredFromUntrustedPeer(t *testing.T) {
	f := ForwardedUser{Header: "Remote-User", Trusted: MustParse("10.0.0.0/8")}
	req := func(peer string, vals ...string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = peer
		for _, v := range vals {
			r.Header.Add("Remote-User", v)
		}
		return r
	}
	if u, ok := f.User(req("10.0.0.2:1", "synthetic-admin")); !ok || u != "synthetic-admin" {
		t.Fatalf("trusted peer: %q %v", u, ok)
	}
	for name, r := range map[string]*http.Request{
		"untrusted peer": req("203.0.113.1:1", "synthetic-admin"),
		"missing":        req("10.0.0.2:1"),
		"empty":          req("10.0.0.2:1", "  "),
		"repeated":       req("10.0.0.2:1", "a", "b"),
		"list":           req("10.0.0.2:1", "a,b"),
		"overlong":       req("10.0.0.2:1", strings.Repeat("a", MaxUserLen+1)),
	} {
		if u, ok := f.User(r); ok {
			t.Errorf("%s: accepted %q", name, u)
		}
	}
	if (ForwardedUser{Header: "Remote-User"}).Enabled() {
		t.Fatal("a header with no trusted proxy is enabled")
	}
}

func TestCheckUserHeader(t *testing.T) {
	for _, ok := range []string{"Remote-User", "x-auth-request-user", "X-Forwarded-User"} {
		if err := CheckUserHeader(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "Authorization", "cookie", "P-Access-Token", "p-access-token-id", "X-TLD-Token", "X-Forwarded-For", "Remote User", strings.Repeat("a", 65)} {
		if err := CheckUserHeader(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
