package logs

import (
	"net/netip"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// Kind says whether a line is a request (access log) or Traefik's own log.
type Kind string

const (
	KindAccess Kind = "access"
	KindError  Kind = "error"
)

// Format is the layout a line was read in.
type Format string

const (
	FormatJSON         Format = "json"        // access log, JSON
	FormatCommon       Format = "common"      // access log, Traefik common format
	FormatGenericCLF   Format = "generic_clf" // access log, genericCLF
	FormatErrorJSON    Format = "error_json"  // Traefik's own log, JSON
	FormatErrorConsole Format = "error_console"
)

// Issue names something the parser noticed on a line without dropping it.
type Issue string

const (
	IssueTimestampMissing Issue = "timestamp_missing"
	IssueTimestampInvalid Issue = "timestamp_invalid"
	IssueStatusInvalid    Issue = "status_invalid"
	IssueClientIPInvalid  Issue = "client_ip_invalid"
	IssuePortInvalid      Issue = "port_invalid"
	IssueNegativeValue    Issue = "negative_value"
)

// Duration precision as Traefik wrote it.
const (
	PrecisionNanoseconds  = "ns"
	PrecisionMilliseconds = "ms"
)

// RecordSource identifies the file generation a record came from. Readers
// fill it (T10.3/T10.4); the parser leaves it zero.
type RecordSource struct {
	Path       string `json:"path,omitempty"`
	Device     uint64 `json:"device,omitempty"`
	Inode      uint64 `json:"inode,omitempty"`
	Generation int64  `json:"generation,omitempty"`
}

// Headers holds logged headers by canonical name. A value Traefik redacted
// is the literal REDACTED.
type Headers struct {
	Request    map[string]string `json:"request,omitempty"`
	Origin     map[string]string `json:"origin,omitempty"`
	Downstream map[string]string `json:"downstream,omitempty"`
}

// ErrorLog holds the fields of a Traefik error-log line.
type ErrorLog struct {
	Level   string            `json:"level"`
	Message string            `json:"message"`
	Fields  map[string]string `json:"fields,omitempty"`
}

// Record is one parsed line. A nil pointer means the line did not carry the
// value; a non-nil pointer to zero means Traefik logged zero.
type Record struct {
	Kind   Kind   `json:"kind"`
	Format Format `json:"format"`

	// StartUTC is the request start (access) or log time (error). It is zero
	// when the line has none or it could not be read; Issues says which.
	StartUTC time.Time `json:"startUTC"`

	ClientHostRaw  *string    `json:"clientHostRaw"`
	ClientAddr     *string    `json:"clientAddr"`
	ClientPort     *int       `json:"clientPort"`
	ClientIP       netip.Addr `json:"clientIP"`
	ClientIPSource string     `json:"clientIPSource,omitempty"`
	ClientUsername *string    `json:"clientUsername"`

	RequestMethod   *string `json:"requestMethod"`
	RequestScheme   *string `json:"requestScheme"`
	RequestProtocol *string `json:"requestProtocol"`
	RequestHost     *string `json:"requestHost"`
	RequestPort     *int    `json:"requestPort"`
	RequestAddr     *string `json:"requestAddr"`
	RequestPath     *string `json:"requestPath"`

	DownstreamStatus *int `json:"downstreamStatus"`
	OriginStatus     *int `json:"originStatus"`
	// StatusValid is false when a status is present but outside 100-599.
	// 0 counts as valid: Traefik logs it when no response was sent.
	StatusValid bool `json:"statusValid"`

	DurationNs        *int64 `json:"durationNs"`
	OriginDurationNs  *int64 `json:"originDurationNs"`
	OverheadNs        *int64 `json:"overheadNs"`
	DurationPrecision string `json:"durationPrecision,omitempty"`

	RequestContentSize    *int64 `json:"requestContentSize"`
	OriginContentSize     *int64 `json:"originContentSize"`
	DownstreamContentSize *int64 `json:"downstreamContentSize"`
	RequestCount          *int64 `json:"requestCount"`
	RetryAttempts         *int64 `json:"retryAttempts"`

	EntryPointName *string `json:"entryPointName"`
	RouterName     *string `json:"routerName"`
	ServiceName    *string `json:"serviceName"`
	ServiceURL     *string `json:"serviceURL"`
	ServiceAddr    *string `json:"serviceAddr"`

	Headers Headers   `json:"headers"`
	Error   *ErrorLog `json:"error,omitempty"`

	// LogLevel is the logger's level on a JSON access line ("info"). It is
	// not part of the request and not in the contract.
	LogLevel string `json:"logLevel,omitempty"`

	Issues []Issue `json:"issues,omitempty"`

	// Filled by readers, not by the parser.
	Source RecordSource `json:"-"`
	Offset int64        `json:"-"`
	Length int64        `json:"-"`
}

func (r *Record) addIssue(i Issue) {
	if !r.HasIssue(i) {
		r.Issues = append(r.Issues, i)
	}
}

// HasIssue reports whether the parser recorded i for this record.
func (r *Record) HasIssue(i Issue) bool {
	for _, have := range r.Issues {
		if have == i {
			return true
		}
	}
	return false
}

func ptr[T any](v T) *T { return &v }

// --- client IP selection -----------------------------------------------------

// Header names ClientIPHeaders understands. ClientHost and then ClientAddr are
// always tried after them.
const (
	HeaderXForwardedFor  = "X-Forwarded-For"
	HeaderXRealIP        = "X-Real-IP"
	HeaderCFConnectingIP = "CF-Connecting-IP"
)

// DefaultClientIPHeaders is the header order used when none is configured.
var DefaultClientIPHeaders = []string{HeaderXForwardedFor}

// DefaultTrustedProxies are the hops skipped when walking a forwarded-for list
// from the right: loopback, private and link-local ranges.
var DefaultTrustedProxies = []netip.Prefix{
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("::1/128"),
	netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("fe80::/10"),
}

// ParseOptions controls client IP selection.
type ParseOptions struct {
	// ClientIPHeaders is tried in order before ClientHost and ClientAddr.
	ClientIPHeaders []string
	// TrustedProxies are skipped when walking a forwarded-for list from the right.
	TrustedProxies []netip.Prefix
}

var defaultOptions atomic.Pointer[ParseOptions]

func init() {
	defaultOptions.Store(&ParseOptions{ClientIPHeaders: DefaultClientIPHeaders, TrustedProxies: DefaultTrustedProxies})
}

// SetDefaultParseOptions replaces the options ParseTraefikLog and ParseRecord
// use. Nil slices fall back to the defaults.
func SetDefaultParseOptions(opts ParseOptions) {
	if opts.ClientIPHeaders == nil {
		opts.ClientIPHeaders = DefaultClientIPHeaders
	}
	if opts.TrustedProxies == nil {
		opts.TrustedProxies = DefaultTrustedProxies
	}
	defaultOptions.Store(&opts)
}

// DefaultParseOptions returns the options in use.
func DefaultParseOptions() ParseOptions { return *defaultOptions.Load() }

// ParseClientIPHeaders reads a comma-separated header list such as
// "CF-Connecting-IP,X-Forwarded-For". Unknown names come back in the second
// result. An empty value gives nil, which means the default.
func ParseClientIPHeaders(value string) (headers []string, unknown []string) {
	for _, part := range strings.Split(value, ",") {
		name := strings.TrimSpace(part)
		switch {
		case name == "":
		case strings.EqualFold(name, HeaderXForwardedFor):
			headers = append(headers, HeaderXForwardedFor)
		case strings.EqualFold(name, HeaderXRealIP):
			headers = append(headers, HeaderXRealIP)
		case strings.EqualFold(name, HeaderCFConnectingIP):
			headers = append(headers, HeaderCFConnectingIP)
		default:
			unknown = append(unknown, name)
		}
	}
	return headers, unknown
}

// ParseTrustedProxies reads a comma-separated list of CIDR prefixes or single
// addresses. An empty value gives nil, which means the default.
func ParseTrustedProxies(value string) (prefixes []netip.Prefix, bad []string) {
	for _, part := range strings.Split(value, ",") {
		s := strings.TrimSpace(part)
		if s == "" {
			continue
		}
		if p, err := netip.ParsePrefix(s); err == nil {
			prefixes = append(prefixes, p.Masked())
			continue
		}
		if a, err := netip.ParseAddr(s); err == nil {
			prefixes = append(prefixes, netip.PrefixFrom(a, a.BitLen()))
			continue
		}
		bad = append(bad, s)
	}
	return prefixes, bad
}

// parseHostAddr normalizes one host entry: a bare address, address:port,
// [v6]:port or [v6]. IPv4-mapped IPv6 addresses are unmapped. It never splits
// on the last colon by hand (#232).
func parseHostAddr(s string) (netip.Addr, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return netip.Addr{}, false
	}
	if a, err := netip.ParseAddr(s); err == nil {
		return a.Unmap(), true
	}
	if ap, err := netip.ParseAddrPort(s); err == nil {
		return ap.Addr().Unmap(), true
	}
	if len(s) > 2 && s[0] == '[' && s[len(s)-1] == ']' {
		if a, err := netip.ParseAddr(s[1 : len(s)-1]); err == nil {
			return a.Unmap(), true
		}
	}
	return netip.Addr{}, false
}

func trusted(a netip.Addr, prefixes []netip.Prefix) bool {
	for _, p := range prefixes {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// selectFromList walks a forwarded-for list from the right and returns the
// first hop that is not a trusted proxy. If every hop is trusted it returns
// the leftmost. An unreadable hop stops the walk: nothing past it can be
// trusted.
func selectFromList(list string, proxies []netip.Prefix) (netip.Addr, bool) {
	parts := strings.Split(list, ",")
	var last netip.Addr
	for i := len(parts) - 1; i >= 0; i-- {
		a, ok := parseHostAddr(parts[i])
		if !ok {
			return netip.Addr{}, false
		}
		last = a
		if !trusted(a, proxies) {
			return a, true
		}
	}
	return last, last.IsValid()
}

// selectClientIP fills ClientIP and ClientIPSource. Headers listed in opts
// come first, then ClientHost (which Traefik overwrites with the raw
// X-Forwarded-For value when it trusts forwarded headers), then the host of
// ClientAddr. Only the first value found decides: falling through to a later
// one after an unreadable value would let a forged header choose the client.
func (r *Record) selectClientIP(opts *ParseOptions) {
	source, value, list := "", "", false
	for _, h := range opts.ClientIPHeaders {
		v := r.Headers.Request[h]
		if v == redacted {
			v = ""
		}
		if v == "" && h == HeaderXForwardedFor && r.ClientHostRaw != nil && strings.Contains(*r.ClientHostRaw, ",") {
			source, value, list = "clientHost", *r.ClientHostRaw, true
			break
		}
		if v != "" {
			source, value, list = "header:"+h, v, h == HeaderXForwardedFor
			break
		}
	}
	switch {
	case source != "":
	case r.ClientHostRaw != nil:
		source, value, list = "clientHost", *r.ClientHostRaw, strings.Contains(*r.ClientHostRaw, ",")
	case r.ClientAddr != nil:
		source, value = "clientAddr", *r.ClientAddr
	default:
		return
	}
	var a netip.Addr
	var ok bool
	if list {
		a, ok = selectFromList(value, opts.TrustedProxies)
	} else {
		a, ok = parseHostAddr(value)
	}
	if !ok {
		r.addIssue(IssueClientIPInvalid)
		parseCounters.clientIPErrors.Add(1)
		return
	}
	r.ClientIP, r.ClientIPSource = a, source
}

const redacted = "REDACTED"

// --- contract form -----------------------------------------------------------

// LogRecordJSON is the contract LogRecord (api/events/log.schema.json): every
// field present, null where the line did not carry a value.
type LogRecordJSON struct {
	Format                 string  `json:"format"`
	Timestamp              *string `json:"timestamp"`
	ClientHost             *string `json:"clientHost"`
	ClientAddr             *string `json:"clientAddr"`
	ClientPort             *int    `json:"clientPort"`
	ClientUsername         *string `json:"clientUsername"`
	RequestMethod          *string `json:"requestMethod"`
	RequestScheme          *string `json:"requestScheme"`
	RequestProtocol        *string `json:"requestProtocol"`
	RequestHost            *string `json:"requestHost"`
	RequestPort            *int    `json:"requestPort"`
	RequestAddr            *string `json:"requestAddr"`
	RequestPath            *string `json:"requestPath"`
	DownstreamStatus       *int    `json:"downstreamStatus"`
	OriginStatus           *int    `json:"originStatus"`
	DurationMs             *int64  `json:"durationMs"`
	OriginDurationMs       *int64  `json:"originDurationMs"`
	OverheadMs             *int64  `json:"overheadMs"`
	RequestContentBytes    *int64  `json:"requestContentBytes"`
	OriginContentBytes     *int64  `json:"originContentBytes"`
	DownstreamContentBytes *int64  `json:"downstreamContentBytes"`
	RequestCount           *int64  `json:"requestCount"`
	RetryAttempts          *int64  `json:"retryAttempts"`
	EntryPointName         *string `json:"entryPointName"`
	RouterName             *string `json:"routerName"`
	ServiceName            *string `json:"serviceName"`
	ServiceURL             *string `json:"serviceUrl"`
	ServiceAddr            *string `json:"serviceAddr"`
	Headers                Headers `json:"headers"`
}

// contractTimestamp is RFC 3339 in UTC with exactly three fraction digits.
const contractTimestamp = "2006-01-02T15:04:05.000Z"

func nsToMs(v *int64) *int64 {
	if v == nil || *v < 0 {
		return nil
	}
	return ptr(*v / int64(time.Millisecond))
}

// statusOrNil keeps any status the contract can hold (0-999).
func statusOrNil(v *int) *int {
	if v == nil || *v < 0 || *v > 999 {
		return nil
	}
	return v
}

func nonNegative(v *int64) *int64 {
	if v == nil || *v < 0 {
		return nil
	}
	return v
}

// LogRecord returns the contract form of an access record. It returns false
// for error-log records, which have no LogRecord.
func (r *Record) LogRecord() (LogRecordJSON, bool) {
	if r.Kind != KindAccess {
		return LogRecordJSON{}, false
	}
	out := LogRecordJSON{
		Format:                 string(r.Format),
		ClientHost:             r.ClientHostRaw,
		ClientAddr:             r.ClientAddr,
		ClientPort:             r.ClientPort,
		ClientUsername:         r.ClientUsername,
		RequestMethod:          r.RequestMethod,
		RequestScheme:          r.RequestScheme,
		RequestProtocol:        r.RequestProtocol,
		RequestHost:            r.RequestHost,
		RequestPort:            r.RequestPort,
		RequestAddr:            r.RequestAddr,
		RequestPath:            r.RequestPath,
		DownstreamStatus:       statusOrNil(r.DownstreamStatus),
		OriginStatus:           statusOrNil(r.OriginStatus),
		DurationMs:             nsToMs(r.DurationNs),
		OriginDurationMs:       nsToMs(r.OriginDurationNs),
		OverheadMs:             nsToMs(r.OverheadNs),
		RequestContentBytes:    nonNegative(r.RequestContentSize),
		OriginContentBytes:     nonNegative(r.OriginContentSize),
		DownstreamContentBytes: nonNegative(r.DownstreamContentSize),
		RequestCount:           nonNegative(r.RequestCount),
		RetryAttempts:          nonNegative(r.RetryAttempts),
		EntryPointName:         r.EntryPointName,
		RouterName:             r.RouterName,
		ServiceName:            r.ServiceName,
		ServiceURL:             r.ServiceURL,
		ServiceAddr:            r.ServiceAddr,
		Headers:                r.Headers,
	}
	if !r.StartUTC.IsZero() {
		out.Timestamp = ptr(r.StartUTC.UTC().Format(contractTimestamp))
	}
	return out, true
}

// --- legacy form -------------------------------------------------------------

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

func portString(p *int) string {
	if p == nil {
		return ""
	}
	return strconv.Itoa(*p)
}

// Legacy converts a record to the TraefikLog the current routes serve. Absent
// values become zero there; the typed record keeps the difference. ClientHost
// is the selected client IP when there is one.
func (r *Record) Legacy() *TraefikLog {
	out := &TraefikLog{
		Kind:                  string(r.Kind),
		ClientAddr:            deref(r.ClientAddr),
		ClientHost:            deref(r.ClientHostRaw),
		ClientPort:            portString(r.ClientPort),
		ClientUsername:        deref(r.ClientUsername),
		DownstreamContentSize: deref(r.DownstreamContentSize),
		DownstreamStatus:      deref(r.DownstreamStatus),
		Duration:              deref(r.DurationNs),
		OriginContentSize:     deref(r.OriginContentSize),
		OriginDuration:        deref(r.OriginDurationNs),
		OriginStatus:          deref(r.OriginStatus),
		Overhead:              deref(r.OverheadNs),
		RequestAddr:           deref(r.RequestAddr),
		RequestContentSize:    deref(r.RequestContentSize),
		RequestCount:          int(deref(r.RequestCount)),
		RequestHost:           deref(r.RequestHost),
		RequestMethod:         deref(r.RequestMethod),
		RequestPath:           deref(r.RequestPath),
		RequestPort:           portString(r.RequestPort),
		RequestProtocol:       deref(r.RequestProtocol),
		RequestScheme:         deref(r.RequestScheme),
		RetryAttempts:         int(deref(r.RetryAttempts)),
		RouterName:            deref(r.RouterName),
		ServiceAddr:           deref(r.ServiceAddr),
		ServiceName:           deref(r.ServiceName),
		ServiceURL:            deref(r.ServiceURL),
		StartUTC:              r.StartUTC,
		EntryPointName:        deref(r.EntryPointName),
		RequestReferer:        r.Headers.Request["Referer"],
		RequestUserAgent:      r.Headers.Request["User-Agent"],
		RequestRefererHeader:  r.Headers.Request["Referer"],
		RequestUserAgentField: r.Headers.Request["User-Agent"],
		RequestCFConnectingIP: r.Headers.Request[HeaderCFConnectingIP],
		RequestXForwardedFor:  r.Headers.Request[HeaderXForwardedFor],
		RequestXRealIP:        r.Headers.Request[HeaderXRealIP],
		DownstreamContentType: r.Headers.Downstream["Content-Type"],
	}
	if r.ClientIP.IsValid() {
		out.ClientHost = r.ClientIP.String()
	}
	if !r.StartUTC.IsZero() {
		out.StartLocal = r.StartUTC.Local()
	}
	out.Level = r.LogLevel
	if r.Error != nil {
		out.Level = r.Error.Level
		out.Msg = r.Error.Message
		if !r.StartUTC.IsZero() {
			out.Time = r.StartUTC.UTC().Format(time.RFC3339Nano)
		}
	}
	return out
}
