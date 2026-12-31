// Package proxyheaders decides what the dashboard believes about a request
// that came through a reverse proxy.
//
// Headers a proxy adds, such as X-Forwarded-For or a forwarded user name,
// can be written by anyone who reaches the dashboard directly. They count
// only when the peer, the address the connection came from, is one of the
// trusted proxies (DASHBOARD_TRUSTED_PROXIES). With none configured, no
// forwarded header counts and every caller is its peer address.
//
// Proxy credentials never become an app identity: Basic Auth headers and
// Pangolin's access token headers (P-Access-Token-Id, P-Access-Token, or
// the p_token query parameter) are not read here or anywhere else, and the
// access log records neither headers nor queries.
package proxyheaders

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// Trusted is a set of proxy address ranges. The zero value trusts no peer.
type Trusted struct {
	prefixes []netip.Prefix
}

// Parse reads a comma-separated list of CIDR ranges or single addresses.
func Parse(list string) (Trusted, error) {
	var t Trusted
	for item := range strings.SplitSeq(list, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if p, err := netip.ParsePrefix(item); err == nil {
			t.prefixes = append(t.prefixes, p.Masked())
			continue
		}
		a, err := netip.ParseAddr(item)
		if err != nil || a.Zone() != "" {
			return Trusted{}, fmt.Errorf("%q is not an address or CIDR range", item)
		}
		a = a.Unmap()
		t.prefixes = append(t.prefixes, netip.PrefixFrom(a, a.BitLen()))
	}
	return t, nil
}

// MustParse is Parse for tests and constants; it panics on a bad list.
func MustParse(list string) Trusted {
	t, err := Parse(list)
	if err != nil {
		panic(err)
	}
	return t
}

// Len is the number of ranges.
func (t Trusted) Len() int { return len(t.prefixes) }

func (t Trusted) contains(a netip.Addr) bool {
	for _, p := range t.prefixes {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// Peer returns the address the connection came from.
func Peer(r *http.Request) (netip.Addr, bool) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	a, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, false
	}
	return a.Unmap().WithZone(""), true
}

// FromTrusted reports whether the request's peer is a trusted proxy.
func (t Trusted) FromTrusted(r *http.Request) bool {
	a, ok := Peer(r)
	return ok && t.contains(a)
}

// Client returns the caller's address. X-Forwarded-For is read only when
// the peer is trusted; then it is read from the right, past every trusted
// hop, and the first untrusted address is the client. Entries to its left
// may be the client's own writing and are never used. An entry that is
// not an address stops the walk at the last hop that was.
func (t Trusted) Client(r *http.Request) (netip.Addr, bool) {
	peer, ok := Peer(r)
	if !ok {
		return netip.Addr{}, false
	}
	if !t.contains(peer) {
		return peer, true
	}
	client := peer
	hops := r.Header.Values("X-Forwarded-For")
	for i := len(hops) - 1; i >= 0; i-- {
		parts := strings.Split(hops[i], ",")
		for j := len(parts) - 1; j >= 0; j-- {
			a, err := netip.ParseAddr(strings.TrimSpace(parts[j]))
			if err != nil || a.Zone() != "" {
				return client, true
			}
			client = a.Unmap()
			if !t.contains(client) {
				return client, true
			}
		}
	}
	return client, true
}

type clientKey struct{}

// Resolve puts the caller's address, as Client finds it, in the request's
// context for ClientFrom.
func Resolve(t Trusted, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a, ok := t.Client(r); ok {
			r = r.WithContext(context.WithValue(r.Context(), clientKey{}, a))
		}
		next.ServeHTTP(w, r)
	})
}

// ClientFrom returns the address Resolve found. Outside Resolve, or for a
// peer that is not an address, it returns the request's peer address, or
// false.
func ClientFrom(r *http.Request) (netip.Addr, bool) {
	if a, ok := r.Context().Value(clientKey{}).(netip.Addr); ok {
		return a, true
	}
	return Peer(r)
}

// ForwardedUser reads a user name a trusted proxy forwarded in a header,
// such as Remote-User from Pangolin, Authelia or Authentik. The header is
// ignored, whatever it holds, when the peer is not a trusted proxy.
type ForwardedUser struct {
	Header  string
	Trusted Trusted
}

// Enabled reports whether a header is configured.
func (f ForwardedUser) Enabled() bool { return f.Header != "" && f.Trusted.Len() > 0 }

// MaxUserLen bounds a forwarded name.
const MaxUserLen = 256

// User returns the forwarded name, and false when none counts: no header
// configured, an untrusted peer, a missing, repeated, empty or overlong
// value.
func (f ForwardedUser) User(r *http.Request) (string, bool) {
	if !f.Enabled() || !f.Trusted.FromTrusted(r) {
		return "", false
	}
	vals := r.Header.Values(f.Header)
	if len(vals) != 1 {
		return "", false
	}
	v := strings.TrimSpace(vals[0])
	if v == "" || len(v) > MaxUserLen || strings.ContainsAny(v, ",\r\n") {
		return "", false
	}
	return v, true
}

// forbiddenUserHeaders can't carry a forwarded user: they carry
// credentials or routing that has its own meaning.
var forbiddenUserHeaders = []string{
	"Authorization", "Proxy-Authorization", "Cookie", "Set-Cookie", "X-Tld-Token",
	"P-Access-Token", "P-Access-Token-Id", "X-Forwarded-For", "X-Forwarded-Host",
	"X-Forwarded-Proto", "X-Forwarded-Prefix", "X-Real-Ip", "Forwarded", "Host", "X-Request-Id",
}

// CheckUserHeader checks a header name for DASHBOARD_FORWARDED_USER_HEADER.
func CheckUserHeader(name string) error {
	if name == "" || len(name) > 64 {
		return fmt.Errorf("want a header name of 1 to 64 characters")
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-'
		if !ok {
			return fmt.Errorf("want letters, digits and '-' only")
		}
	}
	canon := http.CanonicalHeaderKey(name)
	for _, f := range forbiddenUserHeaders {
		if canon == http.CanonicalHeaderKey(f) {
			return fmt.Errorf("%s carries credentials or routing and can't name the user", canon)
		}
	}
	return nil
}
