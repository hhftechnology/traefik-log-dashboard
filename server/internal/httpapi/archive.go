package httpapi

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/oapi-codegen/nullable"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/apitime"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/archive"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/policy"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// Archive routes as the generated server registers them.
const (
	searchArchiveRoute         = http.MethodGet + " " + BaseURL + "/agents/{agentId}/archive/records"
	exportArchiveRoute         = http.MethodGet + " " + BaseURL + "/agents/{agentId}/archive/records/export"
	getArchiveSettingsRoute    = http.MethodGet + " " + BaseURL + "/settings/archive"
	updateArchiveSettingsRoute = http.MethodPatch + " " + BaseURL + "/settings/archive"
	purgeArchiveRoute          = http.MethodDelete + " " + BaseURL + "/settings/archive/records"
)

const codeGatewayTimeout = "gateway_timeout"

// ArchiveProvider returns the raw archive, or nil while the store has not
// opened; its operations then answer 503.
type ArchiveProvider func() *archive.Service

// AuditEvent is one audited action: a settings change, a purge or an
// export. It names what was done, never the data read.
type AuditEvent struct {
	Action string
	Actor  string
	Target string
	Detail map[string]any
}

// AuditFunc records an audited action of the archive or agent handlers.
// The default writes it to the audit log, and to the server log when it
// can't be stored there.
type AuditFunc func(ctx context.Context, e AuditEvent)

// logAudit writes audit events to the server log.
func logAudit(log *slog.Logger) AuditFunc {
	return func(ctx context.Context, e AuditEvent) {
		log.InfoContext(ctx, "audit", "action", e.Action, "actor", e.Actor, "target", e.Target,
			"request_id", RequestIDFrom(ctx), "detail", e.Detail)
	}
}

// archiveHandlers serves archive search and export, and the archive
// settings. Search needs logs:read-sensitive and export logs:export, both
// for the agent in the path, which authorize checks before these run. The
// embedded interface is nil: only the two methods below are routed to it.
type archiveHandlers struct {
	gen.ServerInterface
	svc   ArchiveProvider
	log   *slog.Logger
	audit AuditFunc
	now   func() time.Time
}

func (h archiveHandlers) routes() map[string]http.HandlerFunc {
	wrapper := &gen.ServerInterfaceWrapper{Handler: h, ErrorHandlerFunc: writeRequestError}
	return map[string]http.HandlerFunc{
		searchArchiveRoute:         wrapper.SearchArchive,
		exportArchiveRoute:         wrapper.ExportArchive,
		getArchiveSettingsRoute:    h.getSettings,
		updateArchiveSettingsRoute: h.updateSettings,
		purgeArchiveRoute:          h.purge,
	}
}

func (h archiveHandlers) clock() time.Time {
	if h.now == nil {
		return time.Now().UTC()
	}
	return h.now().UTC()
}

func (h archiveHandlers) service(w http.ResponseWriter, r *http.Request) *archive.Service {
	svc := h.svc()
	if svc == nil {
		writeUnavailable(w, r, h.log, errors.New("the archive is not ready"))
	}
	return svc
}

// filters are a search's or an export's parameters.
type filters struct {
	from, to                                    *gen.Timestamp
	status                                      *gen.StatusQuery
	method                                      *string
	host, service, router, pathPrefix, clientIP *string
}

// query checks the filters and returns the store query and its filter
// key. It answers the request itself and returns false when it can't go
// on.
func (h archiveHandlers) query(w http.ResponseWriter, r *http.Request, agentID string, f filters) (store.ArchiveQuery, string, bool) {
	q := store.ArchiveQuery{AgentID: agentID, From: time.UnixMilli(0).UTC(), To: h.clock()}
	keyQ := store.ArchiveQuery{}
	if f.from != nil {
		q.From, keyQ.From = f.from.UTC(), f.from.UTC()
	}
	if f.to != nil {
		q.To, keyQ.To = f.to.UTC(), f.to.UTC()
	}
	if !q.From.Before(q.To) {
		writeError(w, r, http.StatusBadRequest, codeValidationFailed, "from must be before to.", map[string]any{"parameter": "from"})
		return q, "", false
	}
	if f.status != nil {
		lo, hi, ok := statusRange(*f.status)
		if !ok {
			writeError(w, r, http.StatusBadRequest, codeValidationFailed, "status is a code such as 404 or a class such as 5xx.",
				map[string]any{"parameter": "status"})
			return q, "", false
		}
		q.StatusMin, q.StatusMax = lo, hi
	}
	set := func(dst *string, v *string, name string, maxLen int) bool {
		if v == nil {
			return true
		}
		if *v == "" || len(*v) > maxLen || (name == "pathPrefix" && !strings.HasPrefix(*v, "/")) {
			writeError(w, r, http.StatusBadRequest, codeValidationFailed, "The "+name+" filter is not valid.", map[string]any{"parameter": name})
			return false
		}
		*dst = *v
		return true
	}
	if !set(&q.Method, f.method, "method", 16) || !set(&q.Host, f.host, "host", 253) || !set(&q.Service, f.service, "service", 256) ||
		!set(&q.Router, f.router, "router", 256) || !set(&q.PathPrefix, f.pathPrefix, "pathPrefix", 2048) ||
		!set(&q.ClientIP, f.clientIP, "clientIp", 45) {
		return q, "", false
	}
	keyQ.StatusMin, keyQ.StatusMax = q.StatusMin, q.StatusMax
	keyQ.Method, keyQ.Host, keyQ.Service, keyQ.Router, keyQ.PathPrefix, keyQ.ClientIP = q.Method, q.Host, q.Service, q.Router, q.PathPrefix, q.ClientIP
	return q, archive.FilterKey(keyQ), true
}

// statusRange reads a status filter: a code (404) or a class (5xx).
func statusRange(v string) (lo, hi int64, ok bool) {
	if len(v) != 3 || v[0] < '1' || v[0] > '5' {
		return 0, 0, false
	}
	if v[1:] == "xx" {
		base := int64(v[0]-'0') * 100
		return base, base + 99, true
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return 0, 0, false
	}
	return n, n, true
}

func methodPtr[T ~string](v *T) *string {
	if v == nil {
		return nil
	}
	s := string(*v)
	return &s
}

// SearchArchive serves one page of an agent's archived requests.
func (h archiveHandlers) SearchArchive(w http.ResponseWriter, r *http.Request, agentID gen.AgentIdPath, p gen.SearchArchiveParams) {
	svc := h.service(w, r)
	if svc == nil {
		return
	}
	q, key, ok := h.query(w, r, agentID, filters{from: p.From, to: p.To, status: p.Status, method: methodPtr(p.Method),
		host: p.Host, service: p.Service, router: p.Router, pathPrefix: p.PathPrefix, clientIP: p.ClientIp})
	if !ok {
		return
	}
	q.Limit = archive.DefaultPage
	if p.Limit != nil {
		if *p.Limit < 1 || *p.Limit > archive.MaxPage {
			writeError(w, r, http.StatusBadRequest, codeValidationFailed, "limit takes 1 to 1000.", map[string]any{"parameter": "limit"})
			return
		}
		q.Limit = *p.Limit
	}
	if p.Cursor != nil {
		if err := svc.ParseCursor(*p.Cursor, key, &q); err != nil {
			writeError(w, r, http.StatusBadRequest, codeCursorInvalid, "The cursor is not one this search issued; start again without it.", nil)
			return
		}
	}
	recs, more, err := svc.Search(r.Context(), q)
	if err != nil {
		h.readFailed(w, r, err)
		return
	}
	oldest, newest, has, err := svc.Range(r.Context(), agentID)
	if err != nil {
		h.readFailed(w, r, err)
		return
	}
	page := gen.ArchivePage{Items: make([]gen.ArchiveRecord, 0, len(recs)), NextCursor: nullNull[gen.NextCursor](),
		Range: archiveRange(oldest, newest, has), Status: gen.ArchiveStatus(svc.Status())}
	for _, rec := range recs {
		page.Items = append(page.Items, archiveRecordJSON(rec, true))
	}
	if more {
		page.NextCursor = nullable.NewNullableWithValue(svc.Cursor(agentID, key, recs[len(recs)-1]))
	}
	privateAnswer(w)
	writeJSON(w, http.StatusOK, page)
}

// privateAnswer keeps an answer out of every shared cache: it depends on
// who asks, so no cache may serve it to anyone else.
func privateAnswer(w http.ResponseWriter) {
	w.Header().Set("Vary", "Cookie, X-API-Key")
}

func (h archiveHandlers) readFailed(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, context.DeadlineExceeded) {
		writeError(w, r, http.StatusGatewayTimeout, codeGatewayTimeout, "The search took too long; narrow the filters.", nil)
		return
	}
	writeUnavailable(w, r, h.log, err)
}

func archiveRange(oldest, newest time.Time, ok bool) gen.ArchiveRange {
	if !ok {
		return gen.ArchiveRange{Oldest: nullNull[gen.Timestamp](), Newest: nullNull[gen.Timestamp]()}
	}
	return gen.ArchiveRange{Oldest: nullable.NewNullableWithValue(apitime.New(oldest)),
		Newest: nullable.NewNullableWithValue(apitime.New(newest))}
}

func nullString(s string) nullable.Nullable[string] {
	if s == "" {
		return nullNull[string]()
	}
	return nullable.NewNullableWithValue(s)
}

func nullInt64(p *int64) nullable.Nullable[int64] {
	if p == nil {
		return nullNull[int64]()
	}
	return nullable.NewNullableWithValue(*p)
}

// archiveRecordJSON is a record as the API shows it; withQuery false
// leaves the query string out.
func archiveRecordJSON(rec store.ArchiveRecord, withQuery bool) gen.ArchiveRecord {
	out := gen.ArchiveRecord{
		Id: strconv.FormatInt(rec.ID, 10), Time: apitime.New(rec.Time),
		ClientIp: nullString(rec.ClientIP), Method: nullString(rec.Method), Host: nullString(rec.Host),
		Path: nullString(rec.Path), QueryString: nullNull[string](), Service: nullString(rec.Service),
		Router: nullString(rec.Router), EntryPoint: nullString(rec.EntryPoint),
		DurationMs: nullInt64(rec.DurationMs), SizeBytes: nullInt64(rec.SizeBytes), Status: nullNull[int](),
	}
	if withQuery {
		out.QueryString = nullString(rec.Query)
	}
	if rec.Status != nil {
		out.Status = nullable.NewNullableWithValue(int(*rec.Status))
	}
	return out
}

// exportPage is how many records one export read takes.
const exportPage = 1000

// ExportArchive streams an agent's archived requests as NDJSON or CSV, at
// most archive.ExportCap of them, and audits the export.
func (h archiveHandlers) ExportArchive(w http.ResponseWriter, r *http.Request, agentID gen.AgentIdPath, p gen.ExportArchiveParams) {
	svc := h.service(w, r)
	if svc == nil {
		return
	}
	q, _, ok := h.query(w, r, agentID, filters{from: p.From, to: p.To, status: p.Status, method: methodPtr(p.Method),
		host: p.Host, service: p.Service, router: p.Router, pathPrefix: p.PathPrefix, clientIP: p.ClientIp})
	if !ok {
		return
	}
	format := gen.ExportArchiveParamsFormatNdjson
	if p.Format != nil {
		if !p.Format.Valid() {
			writeError(w, r, http.StatusBadRequest, codeValidationFailed, "format is ndjson or csv.", map[string]any{"parameter": "format"})
			return
		}
		format = *p.Format
	}
	sub, _ := policy.FromContext(r.Context())
	withQuery := policy.Can(sub, policy.LogsReadSensitive, agentID)
	n, err := svc.Count(r.Context(), q, archive.ExportCap+1)
	if err != nil {
		h.readFailed(w, r, err)
		return
	}
	truncated := n > archive.ExportCap
	h.audit(r.Context(), AuditEvent{Action: "archive.export", Actor: callerID(r), Target: agentID, Detail: map[string]any{
		"format": string(format), "records": min(n, archive.ExportCap), "truncated": truncated,
		"filters": filterNames(q), "queryStrings": withQuery,
	}})
	_ = LiftWriteDeadline(w)
	hd := w.Header()
	ext, ctype := "ndjson", "application/x-ndjson"
	if format == gen.ExportArchiveParamsFormatCsv {
		ext, ctype = "csv", "text/csv; charset=utf-8"
	}
	hd.Set("Content-Type", ctype)
	hd.Set("Cache-Control", "no-store")
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("X-Export-Truncated", strconv.FormatBool(truncated))
	hd.Set("Content-Disposition", fmt.Sprintf(`attachment; filename="archive-%s-%s.%s"`, agentID,
		h.clock().Format("20060102T150405Z"), ext))
	privateAnswer(w)
	w.WriteHeader(http.StatusOK)

	var cw *csv.Writer
	enc := json.NewEncoder(w)
	if format == gen.ExportArchiveParamsFormatCsv {
		cw = csv.NewWriter(w)
		_ = cw.Write(archiveCSVHeader)
	}
	written := 0
	for written < archive.ExportCap {
		q.Limit = min(exportPage, archive.ExportCap-written)
		recs, more, err := svc.Search(r.Context(), q)
		if err != nil {
			// The status is sent; the download ends short and the log says why.
			h.log.WarnContext(r.Context(), "archive export ended early", "request_id", RequestIDFrom(r.Context()), "err", err.Error())
			break
		}
		for _, rec := range recs {
			if cw != nil {
				_ = cw.Write(archiveCSVRow(rec, withQuery))
			} else if err := enc.Encode(archiveRecordJSON(rec, withQuery)); err != nil {
				return
			}
		}
		written += len(recs)
		if cw != nil {
			cw.Flush()
			if cw.Error() != nil {
				return
			}
		}
		if !more || len(recs) == 0 {
			break
		}
		last := recs[len(recs)-1]
		q.HasBefore, q.BeforeTime, q.BeforeID = true, last.Time, last.ID
	}
}

// filterNames names the filters an export used, for the audit event; the
// values stay out, since a client address or a path can be personal data.
func filterNames(q store.ArchiveQuery) []string {
	var out []string
	for name, set := range map[string]bool{
		"status": q.StatusMin > 0, "method": q.Method != "", "host": q.Host != "", "service": q.Service != "",
		"router": q.Router != "", "pathPrefix": q.PathPrefix != "", "clientIp": q.ClientIP != "",
	} {
		if set {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

var archiveCSVHeader = []string{"id", "time", "clientIp", "method", "host", "path", "queryString", "status",
	"durationMs", "sizeBytes", "service", "router", "entryPoint"}

func archiveCSVRow(rec store.ArchiveRecord, withQuery bool) []string {
	num := func(p *int64) string {
		if p == nil {
			return ""
		}
		return strconv.FormatInt(*p, 10)
	}
	query := ""
	if withQuery {
		query = rec.Query
	}
	row := []string{strconv.FormatInt(rec.ID, 10), apitime.New(rec.Time).String(), rec.ClientIP, rec.Method, rec.Host,
		rec.Path, query, num(rec.Status), num(rec.DurationMs), num(rec.SizeBytes), rec.Service, rec.Router, rec.EntryPoint}
	for i, v := range row {
		row[i] = csvSafe(v)
	}
	return row
}

// csvSafe keeps a spreadsheet from reading a value as a formula: one that
// starts with =, +, -, @, a tab or a carriage return gets a leading
// apostrophe.
func csvSafe(v string) string {
	if v != "" && strings.ContainsRune("=+-@\t\r", rune(v[0])) {
		return "'" + v
	}
	return v
}

func (h archiveHandlers) getSettings(w http.ResponseWriter, r *http.Request) {
	svc := h.service(w, r)
	if svc == nil {
		return
	}
	h.answer(w, r, svc, http.StatusOK)
}

func (h archiveHandlers) updateSettings(w http.ResponseWriter, r *http.Request) {
	svc := h.service(w, r)
	if svc == nil {
		return
	}
	var body gen.ArchiveSettingsUpdate
	if !decode(w, r, &body) {
		return
	}
	var p archive.Patch
	p.Enabled, p.MaxBytes, p.QueryString = body.Enabled, body.MaxBytes, body.StoreQueryString
	if body.MaxAgeMs != nil {
		d := time.Duration(*body.MaxAgeMs) * time.Millisecond
		if d < archive.MinAge || d > archive.MaxAge {
			invalidField(w, r, http.StatusBadRequest, archive.FieldMaxAge, "The value is outside the allowed range.")
			return
		}
		p.MaxAge = &d
	}
	if body.MaxBytes != nil && (*body.MaxBytes < archive.MinBytes || *body.MaxBytes > archive.MaxBytes) {
		invalidField(w, r, http.StatusBadRequest, archive.FieldMaxBytes, "The value is outside the allowed range.")
		return
	}
	if body.ClientAddress != nil {
		v := string(*body.ClientAddress)
		if v != archive.ClientNone && v != archive.ClientTruncated && v != archive.ClientFull {
			invalidField(w, r, http.StatusBadRequest, archive.FieldClientAddress, "The value is not one of none, truncated or full.")
			return
		}
		p.ClientAddress = &v
	}
	if p.Empty() {
		writeError(w, r, http.StatusBadRequest, codeValidationFailed, "The body changes nothing.", nil)
		return
	}
	before := svc.Current()
	after, err := svc.Update(r.Context(), p)
	var fixed *archive.FixedError
	var se *archive.SettingsError
	switch {
	case errors.As(err, &fixed):
		writeError(w, r, http.StatusConflict, codeConflict, "This value is set by an environment variable.", map[string]any{"field": fixed.Field})
		return
	case errors.As(err, &se):
		invalidField(w, r, http.StatusBadRequest, se.Field, "The value is outside the allowed range.")
		return
	case err != nil:
		writeUnavailable(w, r, h.log, err)
		return
	}
	h.audit(r.Context(), AuditEvent{Action: "archive.settings.update", Actor: callerID(r), Target: "archive",
		Detail: settingsChanges(before, after)})
	h.answer(w, r, svc, http.StatusOK)
}

// settingsChanges lists the values a change set, as before and after.
func settingsChanges(before, after archive.Settings) map[string]any {
	out := map[string]any{}
	add := func(field string, b, a any) {
		if b != a {
			out[field] = map[string]any{"from": b, "to": a}
		}
	}
	add(archive.FieldEnabled, before.Enabled, after.Enabled)
	add(archive.FieldMaxAge, before.MaxAge.Milliseconds(), after.MaxAge.Milliseconds())
	add(archive.FieldMaxBytes, before.MaxBytes, after.MaxBytes)
	add(archive.FieldClientAddress, before.ClientAddress, after.ClientAddress)
	add(archive.FieldQueryString, before.QueryString, after.QueryString)
	return out
}

func (h archiveHandlers) purge(w http.ResponseWriter, r *http.Request) {
	svc := h.service(w, r)
	if svc == nil {
		return
	}
	if r.URL.Query().Get("confirm") != "purge" {
		writeError(w, r, http.StatusBadRequest, codeValidationFailed, "Send confirm=purge to purge the archive.",
			map[string]any{"parameter": "confirm"})
		return
	}
	if err := svc.Purge(r.Context()); err != nil {
		writeUnavailable(w, r, h.log, err)
		return
	}
	h.audit(r.Context(), AuditEvent{Action: "archive.purge", Actor: callerID(r), Target: "archive"})
	h.answer(w, r, svc, http.StatusAccepted)
}

func (h archiveHandlers) answer(w http.ResponseWriter, r *http.Request, svc *archive.Service, status int) {
	st, err := svc.State(r.Context())
	if err != nil {
		writeUnavailable(w, r, h.log, err)
		return
	}
	set := svc.Current()
	out := gen.ArchiveSettings{
		Enabled: set.Enabled, MaxAgeMs: set.MaxAge.Milliseconds(), MaxBytes: set.MaxBytes,
		ClientAddress: gen.ArchiveSettingsClientAddress(set.ClientAddress), StoreQueryString: set.QueryString,
		Fixed: []gen.ArchiveSettingsFixed{},
		State: gen.ArchiveState{
			Status: gen.ArchiveStatus(st.Status), Records: st.Records, StoredBytes: st.Bytes, DroppedRecords: st.Dropped,
			Range: archiveRange(st.Oldest, st.Newest, !st.Oldest.IsZero()), Purging: st.Purging,
			ReserveBytes: nullNull[gen.SizeBytes](), FreeBytes: nullNull[gen.SizeBytes](),
		},
	}
	if st.HasDisk {
		out.State.ReserveBytes = nullable.NewNullableWithValue(gen.SizeBytes(st.Reserve))
		out.State.FreeBytes = nullable.NewNullableWithValue(gen.SizeBytes(st.Free))
	}
	for _, f := range svc.FixedFields() {
		out.Fixed = append(out.Fixed, gen.ArchiveSettingsFixed(f))
	}
	slices.Sort(out.Fixed)
	writeJSON(w, status, out)
}
