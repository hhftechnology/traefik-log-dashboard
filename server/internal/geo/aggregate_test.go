package geo

import (
	"net/netip"
	"testing"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/geo/geotest"
)

func TestClientAddress(t *testing.T) {
	for _, c := range []struct {
		host, addr, want string
	}{
		{"192.0.2.1", "", "192.0.2.1"},
		{" 192.0.2.1 , 10.0.0.1", "", "192.0.2.1"}, // forwarded list: the first
		{"", "192.0.2.2:443", "192.0.2.2"},
		{"", "[2001:db8::1]:443", "2001:db8::1"},
		{"2001:db8::1:443", "", "2001:db8::1:443"}, // a bare IPv6 address is never cut
		{"::ffff:192.0.2.3", "", "192.0.2.3"},
		{"not-an-address", "192.0.2.4:80", "192.0.2.4"}, // host unreadable: the address
		{"unknown", "", ""},
		{"", "", ""},
		{"192.0.2.300", "", ""},
	} {
		got := ""
		if ip, ok := ClientAddress(c.host, c.addr); ok {
			got = ip.String()
		}
		if got != c.want {
			t.Errorf("ClientAddress(%q, %q) = %q, want %q", c.host, c.addr, got, c.want)
		}
	}
}

// TestCountryKeyLocalOnly: the summary key comes from the local file
// alone; private and internal addresses are private, unreadable or
// unlisted ones unknown, and no remote provider is ever asked, even when
// one is configured.
func TestCountryKeyLocalOnly(t *testing.T) {
	path := geotest.WriteCity(t, t.TempDir(),
		geotest.Network{CIDR: "192.0.2.0/24", Country: "DE"},
		geotest.Network{CIDR: "2001:db8::/48", Country: "fr"},    // lower case in the file
		geotest.Network{CIDR: "198.51.100.0/24", Country: "XX1"}, // not a code
	)
	rem := &countingRemote{known: map[netip.Addr]Location{netip.MustParseAddr("203.0.113.1"): {CountryCode: "US"}}}
	r := New(Options{Path: path, Remote: rem, Internal: []netip.Prefix{netip.MustParsePrefix("203.0.113.128/25")}})
	for _, c := range []struct{ host, want string }{
		{"192.0.2.9", "DE"},
		{"2001:db8::9", "FR"},
		{"198.51.100.1", CountryUnknown},
		{"203.0.113.1", CountryUnknown}, // only the remote knows it
		{"203.0.113.200", CountryPrivate},
		{"10.0.0.1", CountryPrivate},
		{"127.0.0.1", CountryPrivate},
		{"fe80::1", CountryPrivate},
		{"100.64.1.1", CountryPrivate},
		{"fd00::1", CountryPrivate},
		{"nonsense", CountryUnknown},
		{"", CountryUnknown},
	} {
		if got := r.CountryKey(c.host, ""); got != c.want {
			t.Errorf("CountryKey(%q) = %q, want %q", c.host, got, c.want)
		}
	}
	if n := rem.calls.Load(); n != 0 {
		t.Fatalf("the remote provider was asked %d times", n)
	}
	if st := r.Status().Cache; st.Entries != 0 || st.Hits+st.Misses != 0 {
		t.Fatalf("summary keys used the lookup cache: %+v", st)
	}
	// Without a file every public address is unknown.
	if got := New(Options{}).CountryKey("192.0.2.9", ""); got != CountryUnknown {
		t.Fatalf("no file: %q", got)
	}
}

func TestAggregateCountries(t *testing.T) {
	counts := map[string]int64{"DE": 5, "FR": 5, "US": 2, CountryPrivate: 3, CountryUnknown: 4, "bad-key": 1}
	c := AggregateCountries(21, counts, 1, 2)
	if c.Requests != 21 || c.Private != 3 || c.Unknown != 5 || len(c.Items) != 2 ||
		c.Items[0] != (CountryCount{"DE", 5}) || c.Items[1] != (CountryCount{"FR", 5}) || c.Other != 3 {
		t.Fatalf("top 2 = %+v", c)
	}
	sum := c.Private + c.Unknown + c.Other
	for _, it := range c.Items {
		sum += it.Requests
	}
	if sum != c.Requests {
		t.Fatalf("parts add up to %d, requests %d", sum, c.Requests)
	}
	if c := AggregateCountries(0, nil, 0, 10); c.Items == nil || len(c.Items) != 0 || c.Other != 0 {
		t.Fatalf("empty = %+v", c)
	}
	for _, k := range []string{"DE", "ZZ"} {
		if !IsCountryCode(k) {
			t.Errorf("%q is a code", k)
		}
	}
	for _, k := range []string{"de", "D", "DEU", "", CountryPrivate, CountryUnknown, "D1"} {
		if IsCountryCode(k) {
			t.Errorf("%q is not a code", k)
		}
	}
}
