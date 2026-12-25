package geo

import (
	"cmp"
	"net/netip"
	"slices"
	"strings"
)

// Keys of the summaries' country dimension that are not country codes.
// Both are lower case, so neither can be read as an ISO 3166-1 code.
const (
	// CountryPrivate counts requests from private, loopback, link-local,
	// CGNAT, ULA and configured internal addresses: they have no place.
	CountryPrivate = "private"
	// CountryUnknown counts requests whose client address is missing, is
	// not an address, or is public but not in the location file.
	CountryUnknown = "unknown"
)

// IsCountryCode reports whether s is an upper-case ISO 3166-1 alpha-2
// code as the contract's CountryCode allows: two letters A to Z.
func IsCountryCode(s string) bool {
	return len(s) == 2 && s[0] >= 'A' && s[0] <= 'Z' && s[1] >= 'A' && s[1] <= 'Z'
}

// ClientAddress reads a record's client address as Traefik logs it: the
// first address of the client host (a comma-separated list when forwarded
// headers are trusted), or else the client address, whose port is
// dropped. It follows Normalize, so a bare IPv6 address is never cut and
// an IPv4-mapped address becomes IPv4.
func ClientAddress(host, addr string) (netip.Addr, bool) {
	if host != "" {
		first, _, _ := strings.Cut(host, ",")
		if ip, err := Normalize(first); err == nil {
			return ip, true
		}
	}
	if addr != "" {
		if ip, err := Normalize(addr); err == nil {
			return ip, true
		}
	}
	return netip.Addr{}, false
}

// CountryKey is the summary key of a record's client address: its
// upper-case ISO country code, CountryPrivate or CountryUnknown. It reads
// the local file only, never the lookup cache or a remote provider, so
// ingestion never waits on the network and one file gives one answer. The
// address itself is never kept.
func (r *Resolver) CountryKey(host, addr string) string {
	ip, ok := ClientAddress(host, addr)
	if !ok {
		return CountryUnknown
	}
	switch r.Classify(ip) {
	case ClassPublic:
	case ClassInvalid:
		return CountryUnknown
	default:
		return CountryPrivate
	}
	db := r.db.Load()
	if db == nil {
		return CountryUnknown
	}
	loc, found, _ := db.lookup(ip)
	if !found || !IsCountryCode(loc.CountryCode) {
		return CountryUnknown
	}
	return loc.CountryCode
}

// CountryCount is one country's requests.
type CountryCount struct {
	Code     string
	Requests int64
}

// Countries are the totals of a merged country dimension.
type Countries struct {
	// Requests is every request; Private, Unknown, Other and the items
	// always add up to it.
	Requests int64
	Private  int64
	Unknown  int64
	// Items are the countries with most requests, largest first, ties by
	// code, cut at top.
	Items []CountryCount
	// Other is the requests from known countries not in Items, the
	// dimension's overflow included.
	Other int64
}

// AggregateCountries turns a merged country dimension into totals:
// requests is every request counted, counts the requests per key and
// overflow the requests the dimension could not keep a key for. A key
// that is neither a country code nor CountryPrivate counts as unknown;
// overflow counts as known countries not listed. top caps the items.
func AggregateCountries(requests int64, counts map[string]int64, overflow int64, top int) Countries {
	out := Countries{Requests: requests, Items: []CountryCount{}}
	var known []CountryCount
	for k, n := range counts {
		switch {
		case k == CountryPrivate:
			out.Private += n
		case IsCountryCode(k):
			known = append(known, CountryCount{k, n})
		default:
			out.Unknown += n
		}
	}
	slices.SortFunc(known, func(a, b CountryCount) int {
		if c := cmp.Compare(b.Requests, a.Requests); c != 0 {
			return c
		}
		return cmp.Compare(a.Code, b.Code)
	})
	out.Other = overflow
	for i, c := range known {
		if i < top {
			out.Items = append(out.Items, c)
		} else {
			out.Other += c.Requests
		}
	}
	return out
}
