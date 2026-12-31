package httpapi

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/oapi-codegen/nullable"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/agentclient"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/apitime"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
)

// Scoped forwarding of agent operations (T11.5). Each operation below is a
// typed v1 operation: authorize has already checked its permission and that
// the caller may see the agent in the path, before any request to the
// agent. Its parameters are validated and bounded here, the agent is called
// through agentclient with the header allowlist, a timeout and a bound on
// the answer, and the answer is checked against the contract before it is
// written. There is no path passthrough: an agent route that is not one of
// these is never requested, and an unknown path under an agent is the API's
// typed 404.

// Agent operation routes as the generated server registers them.
const (
	agentSystemRoute   = http.MethodGet + " " + BaseURL + "/agents/{agentId}/system"
	accessLogsRoute    = http.MethodGet + " " + BaseURL + "/agents/{agentId}/logs/access"
	errorLogsRoute     = http.MethodGet + " " + BaseURL + "/agents/{agentId}/logs/error"
	agentLogFilesRoute = http.MethodGet + " " + BaseURL + "/agents/{agentId}/log-files"
	agentLogFileRoute  = http.MethodGet + " " + BaseURL + "/agents/{agentId}/log-files/{fileName}"
)

// Error codes of forwarded operations. agent_unreachable and
// agent_incompatible are in the contract's list; the others follow its rule
// that a client goes by the HTTP status.
const (
	codeAgentUnreachable  = "agent_unreachable"
	codeAgentTimeout      = "agent_timeout"
	codeAgentUnauthorized = "agent_unauthorized"
	codeAgentUnresolvable = "agent_unresolvable"
	codeAgentIncompatible = "agent_incompatible"
	codeAgentDisabled     = "agent_disabled"
)

// Errors an AgentOpsSource returns.
var (
	// ErrAgentNotFound: no agent with this ID is registered.
	ErrAgentNotFound = errors.New("agent not registered")
	// ErrAgentDisabled: the agent is registered but disabled.
	ErrAgentDisabled = errors.New("agent disabled")
)

// AgentOpsSource gives the client of a registered, enabled agent, with its
// stored credential.
type AgentOpsSource interface {
	AgentClient(ctx context.Context, agentID string) (*agentclient.Client, error)
}

// agentOpsHandlers serves the forwarded operations. The embedded interface
// is nil: only the methods below are routed to it.
type agentOpsHandlers struct {
	gen.ServerInterface
	src AgentOpsSource
	log *slog.Logger
	key *opsCursorKey
}

func (h agentOpsHandlers) routes() map[string]http.HandlerFunc {
	wrapper := &gen.ServerInterfaceWrapper{Handler: h, ErrorHandlerFunc: writeRequestError}
	return map[string]http.HandlerFunc{
		agentSystemRoute:   wrapper.GetAgentSystem,
		accessLogsRoute:    wrapper.ListAccessLogs,
		errorLogsRoute:     wrapper.ListErrorLogs,
		agentLogFilesRoute: wrapper.ListAgentLogFiles,
		agentLogFileRoute:  wrapper.GetAgentLogFile,
	}
}

// client resolves the agent or answers the request.
func (h agentOpsHandlers) client(w http.ResponseWriter, r *http.Request, agentID string) (*agentclient.Client, bool) {
	c, err := h.src.AgentClient(r.Context(), agentID)
	switch {
	case err == nil:
		return c, true
	case errors.Is(err, ErrAgentNotFound):
		writeError(w, r, http.StatusNotFound, codeNotFound, "No such agent.", nil)
	case errors.Is(err, ErrAgentDisabled):
		writeError(w, r, http.StatusBadGateway, codeAgentDisabled, "The agent is disabled; enable it to read from it.", map[string]any{"agentId": agentID})
	default:
		writeUnavailable(w, r, h.log, err)
	}
	return nil, false
}

func opContext(r *http.Request) context.Context {
	return agentclient.WithRequestID(r.Context(), RequestIDFrom(r.Context()))
}

// --- system -----------------------------------------------------------------

func (h agentOpsHandlers) GetAgentSystem(w http.ResponseWriter, r *http.Request, agentID gen.AgentIdPath, _ gen.GetAgentSystemParams) {
	c, ok := h.client(w, r, agentID)
	if !ok {
		return
	}
	s, err := c.System(opContext(r))
	if err != nil {
		h.agentFailed(w, r, agentID, err)
		return
	}
	writeOpJSON(w, systemBody(agentID, s))
}

// maxReportedDisks bounds the disks of a system report.
const maxReportedDisks = 16

// systemBody is the contract's AgentSystem for an agent's report. A value
// out of the contract's range is null; with monitoring disabled every value
// is null and there are no disks, whatever the agent sent (#183).
func systemBody(agentID string, s agentclient.System) gen.AgentSystem {
	var out gen.AgentSystem
	out.AgentId = agentID
	out.Monitoring = "disabled"
	out.CollectedAt = nullable.NewNullNullable[gen.Timestamp]()
	out.Cpu.Cores = nullable.NewNullNullable[int]()
	out.Cpu.UsagePercent = nullable.NewNullNullable[float32]()
	out.Memory.TotalBytes = nullable.NewNullNullable[gen.SizeBytes]()
	out.Memory.UsedBytes = nullable.NewNullNullable[gen.SizeBytes]()
	out.Disks = slices.Grow(out.Disks, 1)[:0] // [] when empty, never null
	if s.Monitoring != "enabled" {
		return out
	}
	out.Monitoring = "enabled"
	if t, ok := contractTime(derefString(s.CollectedAt)); ok {
		out.CollectedAt = nullable.NewNullableWithValue(t)
	}
	if v := s.CPU.Cores; v != nil && *v >= 1 {
		out.Cpu.Cores = nullable.NewNullableWithValue(*v)
	}
	if v := s.CPU.UsagePercent; v != nil && *v >= 0 && *v <= 100 && !math.IsNaN(*v) {
		out.Cpu.UsagePercent = nullable.NewNullableWithValue(float32(*v))
	}
	out.Memory.TotalBytes = sizeOrNull(s.Memory.TotalBytes)
	out.Memory.UsedBytes = sizeOrNull(s.Memory.UsedBytes)
	disks := s.Disks
	if len(disks) > maxReportedDisks {
		disks = disks[:maxReportedDisks]
	}
	out.Disks = slices.Grow(out.Disks, len(disks))
	for _, d := range disks {
		if d.Path == "" || len(d.Path) > 1024 || !utf8.ValidString(d.Path) {
			continue
		}
		out.Disks = out.Disks[:len(out.Disks)+1]
		e := &out.Disks[len(out.Disks)-1]
		e.Path = d.Path
		e.TotalBytes = sizeOrNull(d.TotalBytes)
		e.UsedBytes = sizeOrNull(d.UsedBytes)
	}
	return out
}

// --- log pages --------------------------------------------------------------

// Page parameter bounds of the contract.
const (
	defaultPageLimit = 100
	maxPageLimit     = 1000
	defaultWindow    = time.Hour
)

var (
	statusParam = regexp.MustCompile(`^[1-5]([0-9]{2}|xx)$`)
	fileParam   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,254}$`)
)

// pageParams are a page request's validated parameters. filters holds the
// operation's other parameters as the agent takes them.
type pageParams struct {
	cursor   *string
	limit    int
	from, to *time.Time
	filters  map[string]string
}

// validatePage checks what every page operation takes and answers a value
// out of bounds.
func validatePage(w http.ResponseWriter, r *http.Request, cursor *string, limit *int, from, to *gen.Timestamp) (pageParams, bool) {
	p := pageParams{cursor: cursor, limit: defaultPageLimit, filters: map[string]string{}}
	if limit != nil {
		if *limit < 1 || *limit > maxPageLimit {
			writeError(w, r, http.StatusBadRequest, codeValidationFailed, "limit must be 1 to 1000.", map[string]any{"field": "limit"})
			return p, false
		}
		p.limit = *limit
	}
	if cursor != nil && !validCursorText(*cursor) {
		writeError(w, r, http.StatusBadRequest, codeCursorInvalid, "The cursor is not one this server issued; start again without it.", nil)
		return p, false
	}
	if from != nil {
		t := from.Time
		p.from = &t
	}
	if to != nil {
		t := to.Time
		p.to = &t
	}
	if p.from != nil && p.to != nil && !p.from.Before(*p.to) {
		writeError(w, r, http.StatusBadRequest, codeValidationFailed, "from must be before to.", map[string]any{"field": "from"})
		return p, false
	}
	return p, true
}

// validCursorText applies the contract's Cursor pattern,
// ^[A-Za-z0-9_-]{1,1024}$ (Go's regexp caps repeats at 1000).
func validCursorText(s string) bool {
	if s == "" || len(s) > 1024 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

// setFilter checks a string filter and adds it.
func (p *pageParams) setFilter(w http.ResponseWriter, r *http.Request, name string, v *string, maxLen int, valid func(string) bool) bool {
	if v == nil {
		return true
	}
	if *v == "" || len(*v) > maxLen || !utf8.ValidString(*v) || (valid != nil && !valid(*v)) {
		writeError(w, r, http.StatusBadRequest, codeValidationFailed, name+" is not a valid value.", map[string]any{"field": name})
		return false
	}
	p.filters[name] = *v
	return true
}

var validMethods = map[string]bool{"GET": true, "HEAD": true, "POST": true, "PUT": true, "PATCH": true,
	"DELETE": true, "OPTIONS": true, "CONNECT": true, "TRACE": true}

func (h agentOpsHandlers) ListAccessLogs(w http.ResponseWriter, r *http.Request, agentID gen.AgentIdPath, params gen.ListAccessLogsParams) {
	p, ok := validatePage(w, r, params.Cursor, params.Limit, params.From, params.To)
	if !ok {
		return
	}
	var method *string
	if params.Method != nil {
		m := string(*params.Method)
		method = &m
	}
	if !p.setFilter(w, r, "status", params.Status, 5, statusParam.MatchString) ||
		!p.setFilter(w, r, "method", method, 16, func(s string) bool { return validMethods[s] }) ||
		!p.setFilter(w, r, "host", params.Host, 253, nil) ||
		!p.setFilter(w, r, "service", params.Service, 256, nil) ||
		!p.setFilter(w, r, "router", params.Router, 256, nil) ||
		!p.setFilter(w, r, "pathPrefix", params.PathPrefix, 2048, func(s string) bool { return strings.HasPrefix(s, "/") }) {
		return
	}
	q, ok := h.resolvePage(w, r, agentID, resourceAccess, p)
	if !ok {
		return
	}
	c, ok := h.client(w, r, agentID)
	if !ok {
		return
	}
	page, err := c.AccessLogs(opContext(r), q.agent)
	if err != nil {
		h.agentFailed(w, r, agentID, err)
		return
	}
	writeOpJSON(w, gen.AccessLogPage{
		Items:      h.accessItems(agentID, page.Items),
		NextCursor: h.nextCursor(agentID, resourceAccess, q, page.NextCursor),
	})
}

// errorLevels are the contract's error record levels.
var errorLevels = map[string]bool{"debug": true, "info": true, "warn": true, "error": true, "fatal": true, "panic": true, "unknown": true}

func (h agentOpsHandlers) ListErrorLogs(w http.ResponseWriter, r *http.Request, agentID gen.AgentIdPath, params gen.ListErrorLogsParams) {
	p, ok := validatePage(w, r, params.Cursor, params.Limit, params.From, params.To)
	if !ok {
		return
	}
	if params.Level != nil {
		l := string(*params.Level)
		if !p.setFilter(w, r, "level", &l, 8, func(s string) bool { return errorLevels[s] && s != "unknown" }) {
			return
		}
	}
	q, ok := h.resolvePage(w, r, agentID, resourceError, p)
	if !ok {
		return
	}
	c, ok := h.client(w, r, agentID)
	if !ok {
		return
	}
	page, err := c.ErrorLogs(opContext(r), q.agent)
	if err != nil {
		h.agentFailed(w, r, agentID, err)
		return
	}
	items := make([]gen.ErrorLogRecord, 0, len(page.Items))
	for _, it := range page.Items {
		t, ok := contractTime(it.Time)
		if !ok {
			continue
		}
		level := it.Level
		if !errorLevels[level] {
			level = "unknown"
		}
		items = append(items, gen.ErrorLogRecord{
			Time: t, Level: gen.ErrorLogRecordLevel(level),
			Message: clip(it.Message, 8192), Source: textOrNull(it.Source, 256),
		})
	}
	writeOpJSON(w, gen.ErrorLogPage{Items: items, NextCursor: h.nextCursor(agentID, resourceError, q, page.NextCursor)})
}

func (h agentOpsHandlers) ListAgentLogFiles(w http.ResponseWriter, r *http.Request, agentID gen.AgentIdPath, _ gen.ListAgentLogFilesParams) {
	c, ok := h.client(w, r, agentID)
	if !ok {
		return
	}
	list, err := c.LogFiles(opContext(r))
	if err != nil {
		h.agentFailed(w, r, agentID, err)
		return
	}
	var out gen.LogFileList
	out.Items = slices.Grow(out.Items, max(len(list.Items), 1))[:0] // [] when empty, never null
	total := int64(0)
	totalKnown := true
	seen := map[string]bool{}
	for _, f := range list.Items {
		if !fileParam.MatchString(f.Name) || seen[f.Name] || (f.Kind != "access" && f.Kind != "error") {
			continue
		}
		seen[f.Name] = true
		out.Items = out.Items[:len(out.Items)+1]
		e := &out.Items[len(out.Items)-1]
		e.Name, e.Kind, e.Compressed = f.Name, gen.LogFileListItemsKind(f.Kind), f.Compressed
		e.SizeBytes = sizeOrNull(f.SizeBytes)
		e.ModifiedAt = nullable.NewNullNullable[gen.Timestamp]()
		if t, ok := contractTime(f.ModifiedAt); ok {
			e.ModifiedAt = nullable.NewNullableWithValue(t)
		}
		if f.SizeBytes == nil || *f.SizeBytes < 0 {
			totalKnown = false
		} else {
			total += *f.SizeBytes
		}
	}
	sort.Slice(out.Items, func(i, j int) bool { return out.Items[i].Name < out.Items[j].Name })
	out.FileCount = int64(len(out.Items))
	out.TotalSizeBytes = nullable.NewNullNullable[gen.SizeBytes]()
	if totalKnown {
		out.TotalSizeBytes = nullable.NewNullableWithValue(total)
	}
	writeOpJSON(w, out)
}

func (h agentOpsHandlers) GetAgentLogFile(w http.ResponseWriter, r *http.Request, agentID gen.AgentIdPath, fileName gen.FileNamePath, params gen.GetAgentLogFileParams) {
	if !fileParam.MatchString(fileName) || strings.Contains(fileName, "..") {
		writeError(w, r, http.StatusBadRequest, codeValidationFailed, "The file name must be a name from the file list.", map[string]any{"field": "fileName"})
		return
	}
	p, ok := validatePage(w, r, params.Cursor, params.Limit, nil, nil)
	if !ok {
		return
	}
	res := resourceFile(fileName)
	q, ok := h.resolvePage(w, r, agentID, res, p)
	if !ok {
		return
	}
	c, ok := h.client(w, r, agentID)
	if !ok {
		return
	}
	page, err := c.LogFile(opContext(r), fileName, q.agent.Cursor, q.agent.Limit)
	if err != nil {
		h.agentFailed(w, r, agentID, err)
		return
	}
	writeOpJSON(w, gen.AccessLogPage{Items: h.accessItems(agentID, page.Items), NextCursor: h.nextCursor(agentID, res, q, page.NextCursor)})
}

// accessItems checks the agent's records against the contract. A record
// with no usable time or id is left out; a field out of range is null.
// Countries are looked up by a later packet (geography); until then they
// are null.
func (h agentOpsHandlers) accessItems(agentID string, in []agentclient.AccessItem) []gen.AccessLogRecord {
	out := make([]gen.AccessLogRecord, 0, len(in))
	for _, it := range in {
		t, ok := contractTime(it.Time)
		if !ok || it.ID == "" || len(it.ID) > maxAgentCursor {
			continue
		}
		rec := gen.AccessLogRecord{
			Id:          h.key.encode(agentID, resourceRecord, "", time.Time{}, time.Time{}, it.ID),
			Time:        t,
			ClientIp:    nullable.NewNullNullable[gen.IpAddress](),
			Method:      textOrNull(it.Method, 16),
			Host:        textOrNull(it.Host, 253),
			Path:        textOrNull(it.Path, 2048),
			Status:      nullable.NewNullNullable[int](),
			DurationMs:  nullable.NewNullNullable[gen.DurationMs](),
			SizeBytes:   sizeOrNull(it.SizeBytes),
			Service:     textOrNull(it.Service, 256),
			Router:      textOrNull(it.Router, 256),
			EntryPoint:  textOrNull(it.EntryPoint, 256),
			CountryCode: nullable.NewNullNullable[gen.CountryCode](),
		}
		if it.ClientIP != nil {
			if a, err := netip.ParseAddr(*it.ClientIP); err == nil && a.Zone() == "" {
				rec.ClientIp = nullable.NewNullableWithValue(a.Unmap().String())
			}
		}
		if s := it.Status; s != nil && *s >= 100 && *s <= 599 {
			rec.Status = nullable.NewNullableWithValue(*s)
		}
		if d := it.DurationMs; d != nil && *d >= 0 {
			rec.DurationMs = nullable.NewNullableWithValue(*d)
		}
		out = append(out, rec)
	}
	return out
}

// --- cursors ----------------------------------------------------------------

// Resources a cursor is bound to.
const (
	resourceAccess = "access"
	resourceError  = "error"
	resourceRecord = "record"
)

func resourceFile(name string) string { return "file:" + name }

// maxAgentCursor bounds the agent cursor a dashboard cursor carries.
const maxAgentCursor = 512

// opsCursorKey signs the cursors and record IDs of forwarded operations.
// A dashboard cursor carries the agent's own cursor, bound to the agent ID,
// the resource, the filters asked for and the interval the first page
// pinned. Its text is base64url of
//
//	version | from ms | to ms | agent cursor length | agent cursor | MAC (16)
//
// where the MAC is HMAC-SHA256, under a key drawn at start, over the agent
// ID, the resource, the filters and everything before it. A cursor of
// another agent, resource or filter set, or of an earlier process, fails
// the MAC and is cursor_invalid; clients never parse it.
type opsCursorKey struct{ key [32]byte }

func newOpsCursorKey() *opsCursorKey {
	k := &opsCursorKey{}
	_, _ = rand.Read(k.key[:]) // crypto/rand.Read never fails
	return k
}

const opsCursorVersion = 1

func (k *opsCursorKey) mac(agentID, resource, filters string, body []byte) []byte {
	m := hmac.New(sha256.New, k.key[:])
	for _, s := range []string{"tld-ops-cursor", agentID, resource, filters} {
		m.Write([]byte(s))
		m.Write([]byte{0})
	}
	m.Write(body)
	return m.Sum(nil)[:16]
}

func (k *opsCursorKey) encode(agentID, resource, filters string, from, to time.Time, agentCursor string) string {
	b := []byte{opsCursorVersion}
	b = binary.AppendVarint(b, unixMs(from))
	b = binary.AppendVarint(b, unixMs(to))
	b = binary.AppendUvarint(b, uint64(len(agentCursor)))
	b = append(b, agentCursor...)
	b = append(b, k.mac(agentID, resource, filters, b)...)
	return base64.RawURLEncoding.EncodeToString(b)
}

// decode returns the agent cursor and the pinned interval of a cursor this
// process issued for the agent, resource and filters.
func (k *opsCursorKey) decode(text, agentID, resource, filters string) (agentCursor string, from, to time.Time, ok bool) {
	raw, err := base64.RawURLEncoding.DecodeString(text)
	if err != nil || len(raw) < 1+16 || raw[0] != opsCursorVersion {
		return "", time.Time{}, time.Time{}, false
	}
	body, sum := raw[:len(raw)-16], raw[len(raw)-16:]
	if !hmac.Equal(sum, k.mac(agentID, resource, filters, body)) {
		return "", time.Time{}, time.Time{}, false
	}
	rest := body[1:]
	fromMs, n1 := binary.Varint(rest)
	if n1 <= 0 {
		return "", time.Time{}, time.Time{}, false
	}
	rest = rest[n1:]
	toMs, n2 := binary.Varint(rest)
	if n2 <= 0 {
		return "", time.Time{}, time.Time{}, false
	}
	rest = rest[n2:]
	l, n3 := binary.Uvarint(rest)
	if n3 <= 0 || l != uint64(len(rest)-n3) || l > maxAgentCursor {
		return "", time.Time{}, time.Time{}, false
	}
	return string(rest[n3:]), fromUnixMs(fromMs), fromUnixMs(toMs), true
}

func unixMs(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func fromUnixMs(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}

// resolvedPage is a page request ready for the agent, with what binds its
// next cursor.
type resolvedPage struct {
	agent   agentclient.PageQuery
	filters string
}

// filterKey is the canonical form of a page's filters, which its cursors
// are bound to.
func filterKey(f map[string]string) string {
	keys := make([]string, 0, len(f))
	for k := range f {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(f[k])
		b.WriteByte(0)
	}
	return b.String()
}

// resolvePage pins the interval of a first page (to defaults to now, from
// to an hour before it) and, for a later page, reads the cursor: the
// interval it pinned wins, and a from or to given with it must equal it.
func (h agentOpsHandlers) resolvePage(w http.ResponseWriter, r *http.Request, agentID, resource string, p pageParams) (resolvedPage, bool) {
	q := resolvedPage{filters: filterKey(p.filters)}
	q.agent = agentclient.PageQuery{Limit: p.limit, Filters: p.filters}
	timed := resource == resourceAccess || resource == resourceError
	if p.cursor == nil {
		if timed {
			q.agent.To = time.Now().UTC().Truncate(time.Millisecond)
			if p.to != nil {
				q.agent.To = p.to.UTC()
			}
			q.agent.From = q.agent.To.Add(-defaultWindow)
			if p.from != nil {
				q.agent.From = p.from.UTC()
			}
			if !q.agent.From.Before(q.agent.To) {
				writeError(w, r, http.StatusBadRequest, codeValidationFailed, "from must be before to.", map[string]any{"field": "from"})
				return q, false
			}
		}
		return q, true
	}
	ac, from, to, ok := h.key.decode(*p.cursor, agentID, resource, q.filters)
	if !ok || (p.from != nil && !p.from.Equal(from)) || (p.to != nil && !p.to.Equal(to)) {
		writeError(w, r, http.StatusBadRequest, codeCursorInvalid,
			"The cursor is not one this server issued for this agent, list and filters; start again without it.", nil)
		return q, false
	}
	q.agent.Cursor, q.agent.From, q.agent.To = ac, from, to
	return q, true
}

// nextCursor wraps the agent's next cursor, if any.
func (h agentOpsHandlers) nextCursor(agentID, resource string, q resolvedPage, agentNext *string) nullable.Nullable[gen.NextCursor] {
	if agentNext == nil || *agentNext == "" || len(*agentNext) > maxAgentCursor {
		return nullable.NewNullNullable[gen.NextCursor]()
	}
	return nullable.NewNullableWithValue(h.key.encode(agentID, resource, q.filters, q.agent.From, q.agent.To, *agentNext))
}

// --- answers ----------------------------------------------------------------

// agentFailed answers an agent call that failed. The message names the kind
// of failure and the agent, never its URL or token.
func (h agentOpsHandlers) agentFailed(w http.ResponseWriter, r *http.Request, agentID string, err error) {
	details := map[string]any{"agentId": agentID}
	var se *agentclient.StatusError
	switch {
	case errors.Is(err, context.Canceled):
		// The caller went away; nobody reads the answer.
		return
	case errors.Is(err, agentclient.ErrTimeout):
		writeError(w, r, http.StatusGatewayTimeout, codeAgentTimeout, "The agent did not answer in time.", details)
	case errors.Is(err, agentclient.ErrUnresolvable):
		writeError(w, r, http.StatusBadGateway, codeAgentUnresolvable, "The agent's host does not resolve; check the agent URL.", details)
	case errors.Is(err, agentclient.ErrIncompatible):
		writeError(w, r, http.StatusBadGateway, codeAgentIncompatible, "The agent answered in a form this server can't read; it may run another version.", details)
	case errors.As(err, &se):
		writeAgentRefusal(w, r, se, details)
	default:
		writeError(w, r, http.StatusBadGateway, codeAgentUnreachable, "The agent can't be reached.", details)
	}
}

// writeAgentRefusal answers an agent's refusal.
func writeAgentRefusal(w http.ResponseWriter, r *http.Request, se *agentclient.StatusError, details map[string]any) {
	switch {
	case se.Status == http.StatusUnauthorized || se.Status == http.StatusForbidden:
		writeError(w, r, http.StatusBadGateway, codeAgentUnauthorized, "The agent refused this server's token, or the token lacks the scope this operation needs.", details)
	case se.Status == http.StatusNotFound && se.Code == codeNotFound:
		writeError(w, r, http.StatusNotFound, codeNotFound, "The agent has no such file.", nil)
	case se.Status == http.StatusNotFound || se.Status == http.StatusMethodNotAllowed:
		writeError(w, r, http.StatusBadGateway, codeAgentIncompatible, "The agent has no route for this operation; it may run a version older than v4.", details)
	case se.Code == codeCursorInvalid || se.Code == codeCursorExpired:
		writeError(w, r, http.StatusConflict, codeCursorExpired, "The agent can no longer resume from this cursor; start again without it.", nil)
	case se.Status == http.StatusBadRequest && se.Code == codeBadRequest:
		writeError(w, r, http.StatusBadRequest, codeBadRequest, "This file holds Traefik's own log; read it with the error log list.", nil)
	case se.Status == http.StatusBadRequest:
		writeError(w, r, http.StatusBadRequest, codeValidationFailed, "The agent refused the request's parameters.", nil)
	case se.Status == http.StatusTooManyRequests:
		retry := max(1, min(int(math.Ceil(se.RetryAfter.Seconds())), 60))
		w.Header().Set("Retry-After", strconv.Itoa(retry))
		writeError(w, r, http.StatusTooManyRequests, codeRateLimited, "The agent is limiting requests; try again shortly.", details)
	default:
		writeError(w, r, http.StatusBadGateway, codeAgentUnreachable, "The agent could not answer this request.", details)
	}
}

func writeOpJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, v)
}

// contractTime reads an agent time; a time the contract can't hold is not
// usable.
func contractTime(s string) (gen.Timestamp, bool) {
	if s == "" {
		return gen.Timestamp{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil || t.Year() < 1 || t.Year() > 9999 {
		return gen.Timestamp{}, false
	}
	return apitime.New(t), true
}

func derefString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// textOrNull is a string field of the contract: null when absent or empty,
// cut at maxLen bytes on a character boundary, invalid UTF-8 replaced.
func textOrNull(s *string, maxLen int) nullable.Nullable[string] {
	if s == nil || *s == "" {
		return nullable.NewNullNullable[string]()
	}
	return nullable.NewNullableWithValue(clip(*s, maxLen))
}

// clip cuts s to at most maxLen bytes without splitting a character.
func clip(s string, maxLen int) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	if len(s) <= maxLen {
		return s
	}
	cut := maxLen
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func sizeOrNull(v *int64) nullable.Nullable[gen.SizeBytes] {
	if v == nil || *v < 0 {
		return nullable.NewNullNullable[gen.SizeBytes]()
	}
	return nullable.NewNullableWithValue(*v)
}
