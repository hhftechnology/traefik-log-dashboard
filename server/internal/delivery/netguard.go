package delivery

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"syscall"
	"time"
)

// ErrBlockedAddress means a destination resolved to an address that
// notifications may not reach: loopback, private, link-local, unique-local,
// multicast, unspecified or reserved, unless private targets are allowed.
var ErrBlockedAddress = errors.New("the destination resolves to a private or reserved address")

// Resolver looks up a host's addresses. *net.Resolver is one; tests use a
// stub.
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// Guard decides which addresses notifications may reach. It is applied
// when a connection is made, to every address the host resolves to then,
// so a name that resolved to a public address when the destination was
// saved and to a private one later (DNS rebinding) is still refused.
type Guard struct {
	// AllowPrivate lets notifications reach private and local addresses
	// (ALERT_ALLOW_PRIVATE_WEBHOOKS=true, kept from v3).
	AllowPrivate bool
	// Resolver looks up host names; nil uses net.DefaultResolver.
	Resolver Resolver
	// DialTimeout bounds one connection attempt; zero means 10 seconds.
	DialTimeout time.Duration
}

// blockedPrefixes are refused beside what netip's predicates catch. They
// are reserved or translate to other networks: "this network", the
// carrier-grade NAT range, IETF protocol assignments, benchmarking,
// the reserved class E range and broadcast, and the NAT64 prefixes that
// can reach any IPv4 address, private ones included.
var blockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
}

// BlockedRanges lists every range the guard refuses without
// AllowPrivate, for the documentation and the evidence.
func BlockedRanges() []string {
	out := []string{
		"127.0.0.0/8", "::1/128", // loopback
		"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "fc00::/7", // private and unique-local
		"169.254.0.0/16", "fe80::/10", // link-local
		"224.0.0.0/4", "ff00::/8", // multicast
		"0.0.0.0/32", "::/128", // unspecified
	}
	for _, p := range blockedPrefixes {
		out = append(out, p.String())
	}
	return out
}

// Blocked reports whether ip is one notifications may not reach without
// AllowPrivate. An IPv4 address mapped into IPv6 is judged as IPv4.
func Blocked(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	for _, p := range blockedPrefixes {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

func (g *Guard) allowed(ip netip.Addr) error {
	if g.AllowPrivate || !Blocked(ip) {
		return nil
	}
	return fmt.Errorf("%w (%s)", ErrBlockedAddress, ip.Unmap())
}

func (g *Guard) resolver() Resolver {
	if g.Resolver != nil {
		return g.Resolver
	}
	return net.DefaultResolver
}

// Check resolves host and refuses it when every address it resolves to
// is blocked. It is a courtesy at save time; the guard on each connection
// is what protects. A host that does not resolve now is not refused.
func (g *Guard) Check(ctx context.Context, host string) error {
	if ip, err := netip.ParseAddr(host); err == nil {
		return g.allowed(ip)
	}
	ips, err := g.resolver().LookupNetIP(ctx, "ip", host)
	if err != nil || len(ips) == 0 {
		return nil
	}
	var first error
	for _, ip := range ips {
		err := g.allowed(ip)
		if err == nil {
			return nil
		}
		first = firstErr(first, err)
	}
	return first
}

func firstErr(a, b error) error {
	if a != nil {
		return a
	}
	return b
}

// DialContext resolves addr's host and connects to the first address
// that is allowed, checking each address again as the socket connects.
// It is the transport's only way out, so a redirect or a proxy setting
// cannot route around it.
func (g *Guard) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, portText, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	port, err := net.LookupPort(network, portText)
	if err != nil {
		return nil, err
	}
	var ips []netip.Addr
	if ip, perr := netip.ParseAddr(host); perr == nil {
		ips = []netip.Addr{ip}
	} else if ips, err = g.resolver().LookupNetIP(ctx, "ip", host); err != nil {
		return nil, fmt.Errorf("resolve the destination host: %w", unwrapDNS(err))
	}
	timeout := g.DialTimeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	d := net.Dialer{Timeout: timeout, Control: g.control}
	var errs error
	for _, ip := range ips {
		if err := g.allowed(ip); err != nil {
			errs = firstErr(errs, err)
			continue
		}
		conn, err := d.DialContext(ctx, network, netip.AddrPortFrom(ip.Unmap(), uint16(port)).String())
		if err == nil {
			return conn, nil
		}
		errs = firstErr(errs, err)
		if ctx.Err() != nil {
			break
		}
	}
	if errs == nil {
		errs = errors.New("the destination host has no address")
	}
	return nil, errs
}

// control is the last check, on the address the socket is about to
// connect to.
func (g *Guard) control(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return fmt.Errorf("%w (unreadable address)", ErrBlockedAddress)
	}
	return g.allowed(ap.Addr())
}

// unwrapDNS keeps a lookup error's reason without the resolver's server
// address.
func unwrapDNS(err error) error {
	var de *net.DNSError
	if errors.As(err, &de) {
		switch {
		case de.IsNotFound:
			return errors.New("no such host")
		case de.IsTimeout:
			return errors.New("lookup timed out")
		}
		return errors.New("lookup failed")
	}
	return err
}
