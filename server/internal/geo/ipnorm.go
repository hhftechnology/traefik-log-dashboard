package geo

import (
	"errors"
	"net/netip"
	"strconv"
	"strings"
)

// Class is what kind of address a client address is. Only ClassPublic is
// ever looked up; every other class stays on this server.
type Class string

// Address classes, shared with the web app through
// api/testdata/geo/addresses.json.
const (
	ClassPublic             Class = "public"
	ClassPrivate            Class = "private"
	ClassLoopback           Class = "loopback"
	ClassLinkLocal          Class = "link-local"
	ClassCGNAT              Class = "cgnat"
	ClassULA                Class = "ula"
	ClassInternalConfigured Class = "internal-configured"
	ClassInvalid            Class = "invalid"
)

// ErrInvalidAddress is returned by Normalize for anything that is not an
// IPv4 or IPv6 address, such as a host name, "unknown" or an empty field.
var ErrInvalidAddress = errors.New("not an IPv4 or IPv6 address")

// maxRawAddress is the longest field Normalize reads: a bracketed IPv6
// address with an IPv4 tail, a zone and a port fits easily.
const maxRawAddress = 96

var (
	cgnatRange = netip.MustParsePrefix("100.64.0.0/10")
	ulaRange   = netip.MustParsePrefix("fc00::/7")
)

// Normalize reads a client address as Traefik logs it and returns the
// address alone. It accepts a bare IPv4 or IPv6 address, an IPv4 address
// with a port, and a bracketed IPv6 address with or without a port. A bare
// IPv6 address is never cut: its last group is part of the address, not a
// port (#232). Surrounding spaces and an IPv6 zone are dropped, and an
// IPv4-mapped IPv6 address becomes the IPv4 address. Its String is the
// canonical RFC 5952 form.
func Normalize(raw string) (netip.Addr, error) {
	s := strings.Trim(raw, " \t\r\n\v\f")
	if s == "" || len(s) > maxRawAddress {
		return netip.Addr{}, ErrInvalidAddress
	}
	host := s
	switch {
	case s[0] == '[':
		end := strings.IndexByte(s, ']')
		if end < 0 {
			return netip.Addr{}, ErrInvalidAddress
		}
		host = s[1:end]
		if rest := s[end+1:]; rest != "" && (rest[0] != ':' || !validPort(rest[1:])) {
			return netip.Addr{}, ErrInvalidAddress
		}
		if !strings.Contains(host, ":") {
			return netip.Addr{}, ErrInvalidAddress // only IPv6 is bracketed
		}
	case strings.Count(s, ":") == 1:
		// One colon can only be an IPv4 address and its port.
		h, port, _ := strings.Cut(s, ":")
		if !validPort(port) {
			return netip.Addr{}, ErrInvalidAddress
		}
		host = h
	}
	if i := strings.IndexByte(host, '%'); i >= 0 {
		if !strings.Contains(host[:i], ":") || !validZone(host[i+1:]) {
			return netip.Addr{}, ErrInvalidAddress
		}
		host = host[:i]
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, ErrInvalidAddress
	}
	return addr.Unmap(), nil
}

// validPort reports whether s is a port number: 1 to 5 digits, at most
// 65535.
func validPort(s string) bool {
	if s == "" || len(s) > 5 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	n, err := strconv.Atoi(s)
	return err == nil && n <= 65535
}

// validZone reports whether s is an interface name such as eth0.
func validZone(s string) bool {
	if s == "" || len(s) > 32 {
		return false
	}
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c >= '0' && c <= '9', c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c == '.', c == '_', c == '-':
		default:
			return false
		}
	}
	return true
}

// Classify says what kind of address addr is. The fixed ranges come
// first, so a configured range never makes a private address public;
// internal are the extra ranges an operator keeps off providers (#207).
// Unspecified and multicast addresses count as private: neither is a
// client with a place.
func Classify(addr netip.Addr, internal []netip.Prefix) Class {
	if !addr.IsValid() {
		return ClassInvalid
	}
	addr = addr.Unmap().WithZone("")
	switch {
	case addr.IsLoopback():
		return ClassLoopback
	case addr.IsLinkLocalUnicast():
		return ClassLinkLocal
	case cgnatRange.Contains(addr):
		return ClassCGNAT
	case ulaRange.Contains(addr):
		return ClassULA
	case addr.IsPrivate(), addr.IsUnspecified(), addr.IsMulticast():
		return ClassPrivate
	}
	for _, p := range internal {
		if p.Contains(addr) {
			return ClassInternalConfigured
		}
	}
	return ClassPublic
}

// ParseInternalRanges reads a comma-separated list of prefixes or single
// addresses, such as "198.51.100.0/24, 2001:db8:ffff::/48". A single
// address counts as its own /32 or /128.
func ParseInternalRanges(list string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for item := range strings.SplitSeq(list, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		var p netip.Prefix
		var err error
		if strings.Contains(item, "/") {
			p, err = netip.ParsePrefix(item)
		} else {
			var a netip.Addr
			if a, err = netip.ParseAddr(item); err == nil {
				p = netip.PrefixFrom(a, a.BitLen())
			}
		}
		if err != nil || p.Addr().Zone() != "" {
			return nil, errors.New("want IPv4 or IPv6 prefixes such as 198.51.100.0/24, got " + strconv.Quote(item))
		}
		// An IPv4-mapped prefix would never match: addresses are unmapped.
		if p.Addr().Is4In6() && p.Bits() >= 96 {
			p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
		}
		out = append(out, p.Masked())
	}
	return out, nil
}
