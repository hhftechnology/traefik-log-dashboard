package geo

import (
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
)

// addressTable is api/testdata/geo/addresses.json, which the web app's
// ip-utils tests read too.
type addressTable struct {
	InternalRanges []string `json:"internalRanges"`
	Rows           []struct {
		Input      string `json:"input"`
		Normalized string `json:"normalized"`
		Class      Class  `json:"class"`
		Note       string `json:"note"`
	} `json:"rows"`
}

func loadAddressTable(t *testing.T) addressTable {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "api", "testdata", "geo", "addresses.json"))
	if err != nil {
		t.Fatal(err)
	}
	var tab addressTable
	if err := json.Unmarshal(b, &tab); err != nil {
		t.Fatal(err)
	}
	if len(tab.Rows) == 0 {
		t.Fatal("the address table has no rows")
	}
	return tab
}

func TestNormalizeAndClassifyAddressTable(t *testing.T) {
	tab := loadAddressTable(t)
	internal, err := ParseInternalRanges(joinRanges(tab.InternalRanges))
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range tab.Rows {
		addr, err := Normalize(row.Input)
		got := "invalid"
		if err == nil {
			got = addr.String()
		}
		if got != row.Normalized {
			t.Errorf("Normalize(%q) = %q, want %q (%s)", row.Input, got, row.Normalized, row.Note)
		}
		if c := Classify(addr, internal); c != row.Class {
			t.Errorf("Classify(%q) = %q, want %q (%s)", row.Input, c, row.Class, row.Note)
		}
	}
}

func joinRanges(r []string) string {
	s := ""
	for i, p := range r {
		if i > 0 {
			s += ","
		}
		s += p
	}
	return s
}

func TestClassifyWithoutConfiguredRanges(t *testing.T) {
	if c := Classify(netip.MustParseAddr("198.51.100.23"), nil); c != ClassPublic {
		t.Fatalf("no configured ranges: %q, want public", c)
	}
	if c := Classify(netip.MustParseAddr("10.0.0.1"), []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}); c != ClassPrivate {
		t.Fatalf("a configured range never overrides a fixed one: %q", c)
	}
	if c := Classify(netip.Addr{}, nil); c != ClassInvalid {
		t.Fatalf("zero address: %q", c)
	}
	if Private(netip.Addr{}) || !Private(netip.MustParseAddr("100.64.0.1")) || Private(netip.MustParseAddr("203.0.113.1")) {
		t.Fatal("Private disagrees with Classify")
	}
}

func TestParseInternalRanges(t *testing.T) {
	got, err := ParseInternalRanges(" 198.51.100.7/24 , 203.0.113.9, 2001:db8:ffff::/48,, ::ffff:192.0.2.0/120 ")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"198.51.100.0/24", "203.0.113.9/32", "2001:db8:ffff::/48", "192.0.2.0/24"}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i].String() != want[i] {
			t.Errorf("range %d = %s, want %s", i, got[i], want[i])
		}
	}
	for _, bad := range []string{"example.test", "198.51.100.0/33", "fe80::/10%eth0", "198.51.100.0/24,nope"} {
		if _, err := ParseInternalRanges(bad); err == nil {
			t.Errorf("%q: want an error", bad)
		}
	}
}

func FuzzNormalize(f *testing.F) {
	for _, s := range []string{"203.0.113.7:443", "[2001:db8::1]:80", "fe80::1%eth0", "::ffff:192.0.2.1", "x"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		a, err := Normalize(s)
		if err != nil {
			return
		}
		// The canonical form reads back as itself.
		b, err := Normalize(a.String())
		if err != nil || b != a || a.Zone() != "" || a.Is4In6() {
			t.Fatalf("Normalize(%q) = %v, read back %v %v", s, a, b, err)
		}
	})
}
