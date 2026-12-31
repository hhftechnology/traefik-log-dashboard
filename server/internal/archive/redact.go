package archive

import (
	"encoding/json"
	"net/netip"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// StoredFields lists, in order, every field the archive can keep. Headers,
// the user agent, the referer, TLS details, the backend address, basic
// auth user names and query string values are never stored.
var StoredFields = []string{
	"time", "agent", "method", "host", "path (without the query string)", "status", "durationMs",
	"sizeBytes (response)", "service", "router", "entryPoint",
	"clientIp (only when clientAddress is truncated or full)",
	"queryString (only when storeQueryString is on; keys kept, values replaced by [redacted])",
}

// Redacted replaces every query string value.
const Redacted = "[redacted]"

// Field caps, the contract's maxLength of each field.
const (
	maxMethod = 16
	maxHost   = 253
	maxPath   = 2048
	maxQuery  = 8192
	maxName   = 256
)

// recordFields is the agent's record (api/events/log.schema.json), only
// the fields the archive may keep. Headers are not even decoded.
type recordFields struct {
	Timestamp              *time.Time `json:"timestamp"`
	ClientHost             *string    `json:"clientHost"`
	ClientAddr             *string    `json:"clientAddr"`
	RequestMethod          *string    `json:"requestMethod"`
	RequestHost            *string    `json:"requestHost"`
	RequestPath            *string    `json:"requestPath"`
	DownstreamStatus       *int64     `json:"downstreamStatus"`
	DurationMs             *int64     `json:"durationMs"`
	DownstreamContentBytes *int64     `json:"downstreamContentBytes"`
	EntryPointName         *string    `json:"entryPointName"`
	RouterName             *string    `json:"routerName"`
	ServiceName            *string    `json:"serviceName"`
}

// Redact turns one agent record into what the archive stores under s,
// before anything is written. A record without a timestamp is filed at
// now. ok is false when the record cannot be read.
func Redact(agentID string, raw json.RawMessage, s Settings, now time.Time) (store.ArchiveRecord, bool) {
	var in recordFields
	if err := json.Unmarshal(raw, &in); err != nil {
		return store.ArchiveRecord{}, false
	}
	r := store.ArchiveRecord{AgentID: agentID, Time: now.UTC().Truncate(time.Millisecond)}
	if in.Timestamp != nil && !in.Timestamp.IsZero() {
		r.Time = in.Timestamp.UTC().Truncate(time.Millisecond)
	}
	r.Method = clip(str(in.RequestMethod), maxMethod)
	r.Host = clip(str(in.RequestHost), maxHost)
	if in.RequestPath != nil {
		path, query, _ := strings.Cut(*in.RequestPath, "?")
		r.Path = clip(path, maxPath)
		if s.QueryString {
			r.Query = clip(RedactQuery(query), maxQuery)
		}
	}
	if st := in.DownstreamStatus; st != nil && *st >= 100 && *st <= 599 {
		r.Status = st
	}
	if d := in.DurationMs; d != nil && *d >= 0 {
		r.DurationMs = d
	}
	if b := in.DownstreamContentBytes; b != nil && *b >= 0 {
		r.SizeBytes = b
	}
	r.Service = clip(str(in.ServiceName), maxName)
	r.Router = clip(str(in.RouterName), maxName)
	r.EntryPoint = clip(str(in.EntryPointName), maxName)
	if s.ClientAddress == ClientTruncated || s.ClientAddress == ClientFull {
		if ip, ok := clientIP(in.ClientHost, in.ClientAddr); ok {
			if s.ClientAddress == ClientTruncated {
				ip = Truncate(ip)
			}
			r.ClientIP = ip.String()
		}
	}
	r.Bytes = Size(r)
	return r, true
}

// RedactQuery keeps the keys of a query string and replaces every value
// with [redacted], so the archive shows which parameters were sent but
// never what they held. A key without a value keeps none.
func RedactQuery(q string) string {
	if q == "" {
		return ""
	}
	parts := strings.Split(q, "&")
	out := parts[:0]
	for _, p := range parts {
		if p == "" {
			continue
		}
		if key, _, found := strings.Cut(p, "="); found {
			out = append(out, key+"="+Redacted)
		} else {
			out = append(out, p)
		}
	}
	return strings.Join(out, "&")
}

// clientIP reads the client address: the first address in Traefik's
// client host (a list when forwarded headers are trusted), or else the
// address part of the client address.
func clientIP(host, addr *string) (netip.Addr, bool) {
	if host != nil {
		first, _, _ := strings.Cut(*host, ",")
		if ip, err := netip.ParseAddr(strings.TrimSpace(first)); err == nil {
			return ip.Unmap(), true
		}
	}
	if addr != nil {
		if ap, err := netip.ParseAddrPort(*addr); err == nil {
			return ap.Addr().Unmap(), true
		}
		if ip, err := netip.ParseAddr(*addr); err == nil {
			return ip.Unmap(), true
		}
	}
	return netip.Addr{}, false
}

// Truncate keeps an address's network: its /24 for IPv4, its /48 for
// IPv6, with the rest zeroed.
func Truncate(ip netip.Addr) netip.Addr {
	bits := 48
	if ip.Is4() {
		bits = 24
	}
	p, err := ip.WithZone("").Prefix(bits)
	if err != nil {
		return ip
	}
	return p.Addr()
}

// Size is a record's size as the byte budget counts it: its text and
// numbers plus a fixed overhead for the row and its index entries.
func Size(r store.ArchiveRecord) int64 {
	const overhead = 64
	n := int64(overhead + len(r.AgentID) + len(r.ClientIP) + len(r.Method) + len(r.Host) + len(r.Path) +
		len(r.Query) + len(r.Service) + len(r.Router) + len(r.EntryPoint))
	for _, p := range []*int64{r.Status, r.DurationMs, r.SizeBytes} {
		if p != nil {
			n += 8
		}
	}
	return n
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// clip shortens s to at most n bytes on a rune boundary and drops what is
// not valid UTF-8, so a stored value always fits its contract field.
func clip(s string, n int) string {
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "")
	}
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
