package logs

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// TraefikLog is the record shape the current agent routes serve. New code
// should use Record (ParseRecord), which keeps absent values apart from zero.
type TraefikLog struct {
	Kind                  string    `json:"kind,omitempty"`
	ClientAddr            string    `json:"ClientAddr"`
	ClientHost            string    `json:"ClientHost"`
	ClientPort            string    `json:"ClientPort"`
	ClientUsername        string    `json:"ClientUsername"`
	DownstreamContentSize int64     `json:"DownstreamContentSize"`
	DownstreamStatus      int       `json:"DownstreamStatus"`
	Duration              int64     `json:"Duration"`
	OriginContentSize     int64     `json:"OriginContentSize"`
	OriginDuration        int64     `json:"OriginDuration"`
	OriginStatus          int       `json:"OriginStatus"`
	Overhead              int64     `json:"Overhead"`
	RequestAddr           string    `json:"RequestAddr"`
	RequestContentSize    int64     `json:"RequestContentSize"`
	RequestCount          int       `json:"RequestCount"`
	RequestHost           string    `json:"RequestHost"`
	RequestMethod         string    `json:"RequestMethod"`
	RequestPath           string    `json:"RequestPath"`
	RequestPort           string    `json:"RequestPort"`
	RequestProtocol       string    `json:"RequestProtocol"`
	RequestScheme         string    `json:"RequestScheme"`
	RetryAttempts         int       `json:"RetryAttempts"`
	RouterName            string    `json:"RouterName"`
	ServiceAddr           string    `json:"ServiceAddr"`
	ServiceName           string    `json:"ServiceName"`
	ServiceURL            string    `json:"ServiceURL"`
	StartLocal            time.Time `json:"StartLocal"`
	StartUTC              time.Time `json:"StartUTC"`
	EntryPointName        string    `json:"entryPointName"`
	RequestReferer        string    `json:"RequestReferer,omitempty"`
	RequestUserAgent      string    `json:"RequestUserAgent,omitempty"`
	RequestRefererHeader  string    `json:"request_Referer,omitempty"`
	RequestUserAgentField string    `json:"request_User-Agent,omitempty"`

	// Request headers (Traefik uses the "request_" prefix)
	RequestCFConnectingIP string `json:"request_CF-Connecting-IP,omitempty"`
	RequestXForwardedFor  string `json:"request_X-Forwarded-For,omitempty"`
	RequestXRealIP        string `json:"request_X-Real-IP,omitempty"`

	// Response headers
	DownstreamContentType string `json:"downstream_Content-Type,omitempty"`

	// Error-log fields: level, message and time of a Traefik error-log line.
	Level string `json:"level,omitempty"`
	Msg   string `json:"msg,omitempty"`
	Time  string `json:"time,omitempty"`
}

// ErrNotTraefikLog is returned for a line that is neither a Traefik access-log
// line nor a Traefik error-log line. Callers count it instead of guessing.
var ErrNotTraefikLog = errors.New("not a Traefik log line")

// ErrMalformedCLF is returned for a line that starts like a common-format
// access line but cannot be read to its end.
var ErrMalformedCLF = errors.New("malformed common-format line")

type parserCounters struct {
	json            atomic.Uint64
	traefikCLF      atomic.Uint64
	genericCLF      atomic.Uint64
	errorLog        atomic.Uint64
	unknown         atomic.Uint64
	errors          atomic.Uint64
	timestampErrors atomic.Uint64
	statusInvalid   atomic.Uint64
	clientIPErrors  atomic.Uint64
	oversizedLines  atomic.Uint64
}

var parseCounters parserCounters

// ParserMetrics counts what the parser saw since start or the last reset.
type ParserMetrics struct {
	JSON            uint64 `json:"json"`
	TraefikCLF      uint64 `json:"traefik_clf"`
	GenericCLF      uint64 `json:"generic_clf"`
	ErrorLog        uint64 `json:"error_log"`
	Unknown         uint64 `json:"unknown"`
	Errors          uint64 `json:"errors"`
	TimestampErrors uint64 `json:"timestamp_errors"`
	StatusInvalid   uint64 `json:"status_invalid"`
	ClientIPErrors  uint64 `json:"client_ip_errors"`
	OversizedLines  uint64 `json:"oversized_lines"`
}

func GetParserMetrics() ParserMetrics {
	return ParserMetrics{
		JSON:            parseCounters.json.Load(),
		TraefikCLF:      parseCounters.traefikCLF.Load(),
		GenericCLF:      parseCounters.genericCLF.Load(),
		ErrorLog:        parseCounters.errorLog.Load(),
		Unknown:         parseCounters.unknown.Load(),
		Errors:          parseCounters.errors.Load(),
		TimestampErrors: parseCounters.timestampErrors.Load(),
		StatusInvalid:   parseCounters.statusInvalid.Load(),
		ClientIPErrors:  parseCounters.clientIPErrors.Load(),
		OversizedLines:  parseCounters.oversizedLines.Load(),
	}
}

func ResetParserMetrics() {
	for _, c := range []*atomic.Uint64{
		&parseCounters.json, &parseCounters.traefikCLF, &parseCounters.genericCLF,
		&parseCounters.errorLog, &parseCounters.unknown, &parseCounters.errors,
		&parseCounters.timestampErrors, &parseCounters.statusInvalid,
		&parseCounters.clientIPErrors, &parseCounters.oversizedLines,
	} {
		c.Store(0)
	}
}

// ParseTraefikLog parses one line into the legacy TraefikLog. Blank and
// unrecognised lines return (nil, nil); broken lines return an error.
func ParseTraefikLog(logLine string) (*TraefikLog, error) {
	rec, err := ParseRecord(logLine)
	if err != nil {
		if errors.Is(err, ErrNotTraefikLog) {
			return nil, nil
		}
		return nil, err
	}
	if rec == nil {
		return nil, nil
	}
	return rec.Legacy(), nil
}

// ParseRecord parses one line with the default options. A blank line returns
// (nil, nil); a line that is not Traefik's returns ErrNotTraefikLog.
func ParseRecord(line string) (*Record, error) {
	return parseRecord(line, defaultOptions.Load())
}

// ParseRecordWithOptions is ParseRecord with explicit options.
func ParseRecordWithOptions(line string, opts ParseOptions) (*Record, error) {
	if opts.TrustedProxies == nil {
		opts.TrustedProxies = DefaultTrustedProxies
	}
	return parseRecord(line, &opts)
}

func parseRecord(line string, opts *ParseOptions) (*Record, error) {
	line = strings.TrimSpace(line)
	if line == "" {
		return nil, nil
	}

	var (
		rec *Record
		err error
	)
	switch {
	case line[0] == '{':
		parseCounters.json.Add(1)
		rec, err = parseJSONLine(line)
	case looksLikeConsoleLine(line):
		rec = parseConsoleLine(line)
	default:
		rec, err = parseCLFLine(line)
		if errors.Is(err, ErrNotTraefikLog) {
			parseCounters.unknown.Add(1)
			return nil, err
		}
		if rec != nil && rec.Format == FormatGenericCLF {
			parseCounters.genericCLF.Add(1)
		} else {
			parseCounters.traefikCLF.Add(1)
		}
	}
	if err != nil {
		if errors.Is(err, ErrNotTraefikLog) {
			parseCounters.unknown.Add(1)
		} else {
			parseCounters.errors.Add(1)
		}
		return nil, err
	}

	if rec.Kind == KindError {
		parseCounters.errorLog.Add(1)
	} else {
		rec.checkStatus()
		rec.selectClientIP(opts)
	}
	if rec.HasIssue(IssueTimestampInvalid) {
		parseCounters.timestampErrors.Add(1)
	}
	return rec, nil
}

// checkStatus sets StatusValid. Present statuses must be 0 or 100-599.
func (r *Record) checkStatus() {
	r.StatusValid = true
	for _, s := range []*int{r.DownstreamStatus, r.OriginStatus} {
		if s != nil && *s != 0 && (*s < 100 || *s > 599) {
			r.StatusValid = false
		}
	}
	if !r.StatusValid {
		r.addIssue(IssueStatusInvalid)
		parseCounters.statusInvalid.Add(1)
	}
}

// --- JSON ----------------------------------------------------------------------

// jsonLine holds every key Traefik's JSON access log and its JSON error log
// can write. Pointers keep "absent" apart from zero.
type jsonLine struct {
	ClientAddr            *string `json:"ClientAddr"`
	ClientHost            *string `json:"ClientHost"`
	ClientPort            *string `json:"ClientPort"`
	ClientUsername        *string `json:"ClientUsername"`
	DownstreamContentSize *int64  `json:"DownstreamContentSize"`
	DownstreamStatus      *int64  `json:"DownstreamStatus"`
	Duration              *int64  `json:"Duration"`
	OriginContentSize     *int64  `json:"OriginContentSize"`
	OriginDuration        *int64  `json:"OriginDuration"`
	OriginStatus          *int64  `json:"OriginStatus"`
	Overhead              *int64  `json:"Overhead"`
	RequestAddr           *string `json:"RequestAddr"`
	RequestContentSize    *int64  `json:"RequestContentSize"`
	RequestCount          *int64  `json:"RequestCount"`
	RequestHost           *string `json:"RequestHost"`
	RequestMethod         *string `json:"RequestMethod"`
	RequestPath           *string `json:"RequestPath"`
	RequestPort           *string `json:"RequestPort"`
	RequestProtocol       *string `json:"RequestProtocol"`
	RequestScheme         *string `json:"RequestScheme"`
	RetryAttempts         *int64  `json:"RetryAttempts"`
	RouterName            *string `json:"RouterName"`
	ServiceAddr           *string `json:"ServiceAddr"`
	ServiceName           *string `json:"ServiceName"`
	ServiceURL            *string `json:"ServiceURL"`
	StartLocal            *string `json:"StartLocal"`
	StartUTC              *string `json:"StartUTC"`
	EntryPointName        *string `json:"entryPointName"`

	Level   *string `json:"level"`
	Msg     *string `json:"msg"`
	Message *string `json:"message"`
	Time    *string `json:"time"`
}

func (j *jsonLine) hasAccessKey() bool {
	for _, s := range []*string{j.ClientAddr, j.ClientHost, j.ClientPort, j.ClientUsername, j.RequestAddr,
		j.RequestHost, j.RequestMethod, j.RequestPath, j.RequestPort, j.RequestProtocol, j.RequestScheme,
		j.RouterName, j.ServiceAddr, j.ServiceName, j.ServiceURL, j.StartLocal, j.StartUTC, j.EntryPointName} {
		if s != nil {
			return true
		}
	}
	for _, n := range []*int64{j.DownstreamContentSize, j.DownstreamStatus, j.Duration, j.OriginContentSize,
		j.OriginDuration, j.OriginStatus, j.Overhead, j.RequestContentSize, j.RequestCount, j.RetryAttempts} {
		if n != nil {
			return true
		}
	}
	return false
}

func parseJSONLine(line string) (*Record, error) {
	var j jsonLine
	if err := json.Unmarshal([]byte(line), &j); err != nil {
		return nil, fmt.Errorf("invalid JSON log line: %w", err)
	}

	// Traefik's own JSON log has "message" and never a start time. Its
	// context keys (routerName, entryPointName) overlap the access keys, so
	// "message" decides first.
	switch {
	case j.Message != nil && j.StartUTC == nil && j.StartLocal == nil:
		return parseJSONErrorLine(line, &j, deref(j.Message))
	case j.hasAccessKey():
		return parseJSONAccessLine(line, &j), nil
	case j.Level != nil || j.Msg != nil || j.Time != nil:
		return parseJSONErrorLine(line, &j, deref(j.Msg))
	}
	return nil, ErrNotTraefikLog
}

func parseJSONErrorLine(line string, j *jsonLine, message string) (*Record, error) {
	rec := &Record{Kind: KindError, Format: FormatErrorJSON,
		Error: &ErrorLog{Level: strings.ToLower(deref(j.Level)), Message: message}}
	rec.StartUTC = parseRFC3339(rec, j.Time)

	var raw map[string]any
	if err := json.Unmarshal([]byte(line), &raw); err != nil {
		return nil, fmt.Errorf("invalid JSON log line: %w", err)
	}
	for k, v := range raw {
		switch k {
		case "level", "message", "msg", "time":
			continue
		}
		if rec.Error.Fields == nil {
			rec.Error.Fields = map[string]string{}
		}
		rec.Error.Fields[k] = jsonValueString(v)
	}
	return rec, nil
}

func jsonValueString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case nil:
		return ""
	default:
		b, _ := json.Marshal(x)
		return string(b)
	}
}

// nonEmpty turns "" into nil: the contract has no empty strings.
func nonEmpty(s *string) *string {
	if s == nil || *s == "" {
		return nil
	}
	return s
}

// orDash turns "" and "-" into nil, for fields Traefik prints "-" in.
func orDash(s *string) *string {
	if s == nil || *s == "" || *s == "-" {
		return nil
	}
	return s
}

func parsePort(rec *Record, s *string) *int {
	if orDash(s) == nil {
		return nil
	}
	n, err := strconv.Atoi(*s)
	if err != nil || n < 1 || n > 65535 {
		rec.addIssue(IssuePortInvalid)
		return nil
	}
	return &n
}

func intStatus(v *int64) *int {
	if v == nil {
		return nil
	}
	if *v > 1<<31-1 || *v < -(1<<31) {
		return ptr(-1)
	}
	return ptr(int(*v))
}

func parseRFC3339(rec *Record, s *string) time.Time {
	if orDash(s) == nil {
		rec.addIssue(IssueTimestampMissing)
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, *s)
	if err != nil {
		rec.addIssue(IssueTimestampInvalid)
		return time.Time{}
	}
	return startTime(rec, t)
}

// startTime keeps t unless it is Go's zero time, which Traefik writes when it
// has no start time; that counts as missing.
func startTime(rec *Record, t time.Time) time.Time {
	t = t.UTC()
	if t.IsZero() {
		rec.addIssue(IssueTimestampMissing)
	}
	return t
}

func parseJSONAccessLine(line string, j *jsonLine) *Record {
	rec := &Record{
		Kind:                  KindAccess,
		Format:                FormatJSON,
		ClientHostRaw:         orDash(j.ClientHost),
		ClientAddr:            nonEmpty(j.ClientAddr),
		ClientUsername:        orDash(j.ClientUsername),
		RequestMethod:         nonEmpty(j.RequestMethod),
		RequestScheme:         nonEmpty(j.RequestScheme),
		RequestProtocol:       nonEmpty(j.RequestProtocol),
		RequestHost:           nonEmpty(j.RequestHost),
		RequestAddr:           nonEmpty(j.RequestAddr),
		RequestPath:           nonEmpty(j.RequestPath),
		DownstreamStatus:      intStatus(j.DownstreamStatus),
		OriginStatus:          intStatus(j.OriginStatus),
		DurationNs:            j.Duration,
		OriginDurationNs:      j.OriginDuration,
		OverheadNs:            j.Overhead,
		RequestContentSize:    j.RequestContentSize,
		OriginContentSize:     j.OriginContentSize,
		DownstreamContentSize: j.DownstreamContentSize,
		RequestCount:          j.RequestCount,
		RetryAttempts:         j.RetryAttempts,
		EntryPointName:        nonEmpty(j.EntryPointName),
		RouterName:            nonEmpty(j.RouterName),
		ServiceName:           nonEmpty(j.ServiceName),
		ServiceURL:            nonEmpty(j.ServiceURL),
		ServiceAddr:           nonEmpty(j.ServiceAddr),
		LogLevel:              deref(j.Level),
	}
	rec.ClientPort = parsePort(rec, j.ClientPort)
	rec.RequestPort = parsePort(rec, j.RequestPort)
	if rec.DurationNs != nil || rec.OriginDurationNs != nil || rec.OverheadNs != nil {
		rec.DurationPrecision = PrecisionNanoseconds
	}
	for _, n := range []*int64{rec.DurationNs, rec.OriginDurationNs, rec.OverheadNs, rec.RequestContentSize,
		rec.OriginContentSize, rec.DownstreamContentSize, rec.RequestCount, rec.RetryAttempts} {
		if n != nil && *n < 0 {
			rec.addIssue(IssueNegativeValue)
		}
	}

	// StartUTC first; Traefik's docs drop it for local time, so StartLocal
	// (which carries its offset) is next. The logger's "time" is when the
	// line was written, not when the request started, so it is not used.
	switch {
	case orDash(j.StartUTC) != nil:
		rec.StartUTC = parseRFC3339(rec, j.StartUTC)
	case orDash(j.StartLocal) != nil:
		rec.StartUTC = parseRFC3339(rec, j.StartLocal)
	default:
		rec.addIssue(IssueTimestampMissing)
	}

	if strings.Contains(line, `"request_`) || strings.Contains(line, `"origin_`) || strings.Contains(line, `"downstream_`) {
		rec.Headers = jsonHeaders(line)
	}
	return rec
}

func jsonHeaders(line string) Headers {
	var raw map[string]json.RawMessage
	var h Headers
	if json.Unmarshal([]byte(line), &raw) != nil {
		return h
	}
	for k, v := range raw {
		var dst *map[string]string
		var name string
		switch {
		case strings.HasPrefix(k, "request_"):
			dst, name = &h.Request, k[len("request_"):]
		case strings.HasPrefix(k, "origin_"):
			dst, name = &h.Origin, k[len("origin_"):]
		case strings.HasPrefix(k, "downstream_"):
			dst, name = &h.Downstream, k[len("downstream_"):]
		default:
			continue
		}
		var s string
		if name == "" || json.Unmarshal(v, &s) != nil {
			continue
		}
		if *dst == nil {
			*dst = map[string]string{}
		}
		(*dst)[name] = s
	}
	return h
}

// --- Traefik's console (common) error log ------------------------------------

var consoleLevels = map[string]string{
	"TRC": "trace", "DBG": "debug", "INF": "info", "WRN": "warn",
	"ERR": "error", "FTL": "fatal", "PNC": "panic", "???": "unknown",
}

// looksLikeConsoleLine matches zerolog's ConsoleWriter as Traefik sets it up:
// "<RFC 3339 time> <LVL> message key=value ...".
func looksLikeConsoleLine(line string) bool {
	if len(line) < 16 || line[4] != '-' || line[7] != '-' || line[10] != 'T' {
		return false
	}
	for _, i := range []int{0, 1, 2, 3, 5, 6, 8, 9} {
		if line[i] < '0' || line[i] > '9' {
			return false
		}
	}
	sp := strings.IndexByte(line, ' ')
	if sp < 0 || len(line) < sp+4 {
		return false
	}
	_, ok := consoleLevels[line[sp+1:sp+4]]
	return ok && (len(line) == sp+4 || line[sp+4] == ' ')
}

func parseConsoleLine(line string) *Record {
	sp := strings.IndexByte(line, ' ')
	ts := line[:sp]
	rec := &Record{Kind: KindError, Format: FormatErrorConsole,
		Error: &ErrorLog{Level: consoleLevels[line[sp+1:sp+4]]}}
	rec.StartUTC = parseRFC3339(rec, &ts)

	rest := ""
	if len(line) > sp+4 {
		rest = line[sp+5:]
	}
	tokens := consoleTokens(rest)
	first := len(tokens)
	for first > 0 && tokens[first-1].isKV {
		first--
	}
	msgEnd := len(rest)
	if first < len(tokens) {
		msgEnd = tokens[first].start
	}
	rec.Error.Message = strings.TrimSpace(rest[:msgEnd])
	for _, t := range tokens[first:] {
		if rec.Error.Fields == nil {
			rec.Error.Fields = map[string]string{}
		}
		rec.Error.Fields[t.key] = t.value
	}
	return rec
}

type consoleToken struct {
	start      int
	isKV       bool
	key, value string
}

// consoleTokens splits on spaces, keeping key="quoted value" in one token.
func consoleTokens(s string) []consoleToken {
	var out []consoleToken
	i := 0
	for i < len(s) {
		if s[i] == ' ' {
			i++
			continue
		}
		start := i
		eq := -1
		for i < len(s) && s[i] != ' ' {
			if s[i] == '=' && eq < 0 {
				eq = i
				if i+1 < len(s) && s[i+1] == '"' {
					// Quoted value: find the closing quote, skipping escapes.
					j := i + 2
					for j < len(s) && s[j] != '"' {
						if s[j] == '\\' {
							j++
						}
						j++
					}
					if j >= len(s) {
						i = len(s)
						break
					}
					i = j + 1
					continue
				}
			}
			i++
		}
		tok := consoleToken{start: start}
		if eq > start && validKey(s[start:eq]) {
			tok.isKV, tok.key = true, s[start:eq]
			v := s[eq+1 : i]
			if len(v) >= 2 && v[0] == '"' {
				if u, err := strconv.Unquote(v); err == nil {
					v = u
				}
			}
			tok.value = v
		}
		out = append(out, tok)
	}
	return out
}

func validKey(k string) bool {
	for i := 0; i < len(k); i++ {
		c := k[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '.' || c == '-') {
			return false
		}
	}
	return true
}

// --- common and genericCLF access log ----------------------------------------

// clfTimeLayout is the time layout both CLF formatters use.
const clfTimeLayout = "02/Jan/2006:15:04:05 -0700"

// parseCLFLine reads Traefik's common and genericCLF lines with a scanner
// (decision recorded for T10.2): Traefik writes
//
//	%s - %s [%s] "%s %s %s" %v %v %s %s [%v %s %s %dms]
//
// quoting referer, user agent, router and service URL with only `"` escaped
// as `\"`. The host may be a forwarded-for list with spaces, so the line is
// anchored on its fixed separators instead of being split on spaces.
func parseCLFLine(line string) (*Record, error) {
	hostEnd := strings.Index(line, " - ")
	if hostEnd <= 0 {
		return nil, ErrNotTraefikLog
	}
	host := line[:hostEnd]
	rest := line[hostEnd+3:]
	userEnd := strings.Index(rest, " [")
	if userEnd <= 0 || strings.IndexByte(rest[:userEnd], ' ') >= 0 {
		return nil, ErrNotTraefikLog
	}
	user := rest[:userEnd]
	rest = rest[userEnd+2:]
	tsEnd := strings.Index(rest, `] "`)
	if tsEnd < 0 {
		return nil, ErrNotTraefikLog
	}
	ts := rest[:tsEnd]
	rest = rest[tsEnd+3:]
	// The request is not escaped; Traefik's request path never holds a raw quote.
	reqEnd := strings.IndexByte(rest, '"')
	if reqEnd < 0 {
		return nil, ErrNotTraefikLog
	}
	request := rest[:reqEnd]
	s := clfScanner{s: rest[reqEnd+1:]}

	rec := &Record{Kind: KindAccess, Format: FormatGenericCLF}
	rec.ClientHostRaw = orDash(&host)
	// Traefik prints the host alone, but a "[v6]:port" or "v4:port" host is
	// kept apart into address and port rather than read as one name.
	if ap, err := netip.ParseAddrPort(host); err == nil {
		addr, port := ap.Addr().Unmap().String(), int(ap.Port())
		rec.ClientHostRaw, rec.ClientAddr = &addr, &host
		if port > 0 {
			rec.ClientPort = &port
		}
	}
	rec.ClientUsername = orDash(&user)
	if ts == "-" {
		rec.addIssue(IssueTimestampMissing)
	} else if t, err := time.Parse(clfTimeLayout, ts); err == nil {
		rec.StartUTC = startTime(rec, t)
	} else {
		rec.addIssue(IssueTimestampInvalid)
	}
	setCLFRequest(rec, request)

	status, okStatus := s.number()
	size, okSize := s.number()
	referer, okRef := s.quoted()
	agent, okAgent := s.quoted()
	if !okStatus || !okSize || !okRef || !okAgent {
		return nil, fmt.Errorf("%w: status, size, referer or user agent", ErrMalformedCLF)
	}
	rec.DownstreamStatus = intStatus(status)
	rec.DownstreamContentSize = size
	setCLFHeader(rec, "Referer", referer)
	setCLFHeader(rec, "User-Agent", agent)
	if s.done() {
		return rec, nil
	}

	count, okCount := s.number()
	router, okRouter := s.quoted()
	service, okService := s.quoted()
	ms, okDur := s.millis()
	if !okCount || !okRouter || !okService || !okDur || !s.done() {
		return nil, fmt.Errorf("%w: request count, router, service URL or duration", ErrMalformedCLF)
	}
	rec.Format = FormatCommon
	rec.RequestCount = count
	rec.RouterName = orDash(router)
	rec.ServiceURL = orDash(service)
	rec.DurationNs = ptr(ms * int64(time.Millisecond))
	rec.DurationPrecision = PrecisionMilliseconds
	return rec, nil
}

// setCLFRequest splits "<method> <path> <protocol>"; any part may be "-".
func setCLFRequest(rec *Record, request string) {
	if request == "-" || request == "" {
		return
	}
	first := strings.IndexByte(request, ' ')
	last := strings.LastIndexByte(request, ' ')
	if first < 0 {
		rec.RequestMethod = orDash(ptr(request))
		return
	}
	method := request[:first]
	rec.RequestMethod = orDash(&method)
	if first == last {
		path := request[first+1:]
		rec.RequestPath = orDash(&path)
		return
	}
	path, proto := request[first+1:last], request[last+1:]
	rec.RequestPath = orDash(&path)
	rec.RequestProtocol = orDash(&proto)
}

func setCLFHeader(rec *Record, name string, value *string) {
	if orDash(value) == nil {
		return
	}
	if rec.Headers.Request == nil {
		rec.Headers.Request = map[string]string{}
	}
	rec.Headers.Request[name] = *value
}

type clfScanner struct{ s string }

func (c *clfScanner) done() bool { return c.s == "" }

// space consumes the single space before a field.
func (c *clfScanner) space() bool {
	if c.s == "" || c.s[0] != ' ' {
		return false
	}
	c.s = c.s[1:]
	return true
}

// number reads " <digits>" or " -" (absent).
func (c *clfScanner) number() (*int64, bool) {
	if !c.space() {
		return nil, false
	}
	end := strings.IndexByte(c.s, ' ')
	if end < 0 {
		end = len(c.s)
	}
	tok := c.s[:end]
	c.s = c.s[end:]
	if tok == "-" {
		return nil, true
	}
	if tok == "" || len(tok) > 18 {
		return nil, false
	}
	for i := 0; i < len(tok); i++ {
		if tok[i] < '0' || tok[i] > '9' {
			return nil, false
		}
	}
	n, err := strconv.ParseInt(tok, 10, 64)
	return &n, err == nil
}

// quoted reads ` "<value>"`, where `\"` stands for a quote inside the value.
// Traefik escapes nothing else, so a backslash before any other byte is kept.
func (c *clfScanner) quoted() (*string, bool) {
	if !c.space() || c.s == "" || c.s[0] != '"' {
		return nil, false
	}
	body := c.s[1:]
	var b []byte
	for i := 0; i < len(body); i++ {
		switch {
		case body[i] == '\\' && i+1 < len(body) && body[i+1] == '"':
			if b == nil {
				b = append(make([]byte, 0, len(body)), body[:i]...)
			}
			b = append(b, '"')
			i++
		case body[i] == '"':
			v := body[:i]
			if b != nil {
				v = string(b)
			}
			c.s = body[i+1:]
			return &v, true
		default:
			if b != nil {
				b = append(b, body[i])
			}
		}
	}
	return nil, false
}

// millis reads " <digits>ms".
func (c *clfScanner) millis() (int64, bool) {
	if !c.space() {
		return 0, false
	}
	end := strings.IndexByte(c.s, ' ')
	if end < 0 {
		end = len(c.s)
	}
	tok := c.s[:end]
	c.s = c.s[end:]
	if !strings.HasSuffix(tok, "ms") || len(tok) < 3 || len(tok) > 20 {
		return 0, false
	}
	for i := 0; i < len(tok)-2; i++ {
		if tok[i] < '0' || tok[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseInt(tok[:len(tok)-2], 10, 64)
	return n, err == nil && n <= (1<<63-1)/int64(time.Millisecond)
}

// --- batches -------------------------------------------------------------------

// ParseTraefikLogs parses multiple lines sequentially.
func ParseTraefikLogs(logLines []string) []*TraefikLog {
	logs := make([]*TraefikLog, 0, len(logLines))
	for _, line := range logLines {
		log, err := ParseTraefikLog(line)
		if err == nil && log != nil {
			logs = append(logs, log)
		}
	}
	return logs
}

func ParseTraefikLogsBatched(logLines []string, batchSize int) []*TraefikLog {
	if batchSize <= 0 {
		batchSize = 1000
	}

	numBatches := (len(logLines) + batchSize - 1) / batchSize
	results := make([][]*TraefikLog, numBatches)

	var wg sync.WaitGroup
	for i := 0; i < numBatches; i++ {
		wg.Add(1)
		go func(batchIdx int) {
			defer wg.Done()
			start := batchIdx * batchSize
			end := min(start+batchSize, len(logLines))
			results[batchIdx] = ParseTraefikLogs(logLines[start:end])
		}(i)
	}
	wg.Wait()

	totalLogs := 0
	for _, batch := range results {
		totalLogs += len(batch)
	}
	merged := make([]*TraefikLog, 0, totalLogs)
	for _, batch := range results {
		merged = append(merged, batch...)
	}
	return merged
}

// sortedKeys is used by tests and evidence to print maps in a stable order.
func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
