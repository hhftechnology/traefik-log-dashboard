package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/oapi-codegen/nullable"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/apitime"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/audit"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// storeAudit records the archive's audited actions in the audit log of
// src, each in its own transaction. Until the store has opened, or when
// an event does not fit the audit catalog, it writes to the server log
// instead, so nothing audited is ever dropped silently.
func storeAudit(src AuditProvider, log *slog.Logger) AuditFunc {
	fallback := logAudit(log)
	return func(ctx context.Context, e AuditEvent) {
		var events store.Audit
		if src != nil {
			events = src()
		}
		if events == nil {
			fallback(ctx, e)
			return
		}
		rec := audit.NewRecorder(events, audit.RecorderOptions{Logger: log})
		if err := rec.Record(ctx, handlerEntry(e)); err != nil {
			log.WarnContext(ctx, "audit event could not be stored", "action", e.Action, "err", err)
			fallback(ctx, e)
		}
	}
}

// handlerEntry turns an archive or agent handler's event into an audit
// entry with typed details.
func handlerEntry(e AuditEvent) audit.Entry {
	out := audit.Entry{Action: audit.Action(e.Action), TargetID: e.Target}
	switch out.Action {
	case audit.ArchiveExported:
		format, _ := e.Detail["format"].(string)
		records, _ := e.Detail["records"].(int)
		truncated, _ := e.Detail["truncated"].(bool)
		filters, _ := e.Detail["filters"].([]string)
		query, _ := e.Detail["queryStrings"].(bool)
		out.Details = audit.Details{Format: format, Records: records, Truncated: truncated, Filters: filters, QueryStrings: query}
	case audit.ArchiveSettingsChanged:
		for field := range e.Detail {
			out.Details.Fields = append(out.Details.Fields, field)
		}
		slices.Sort(out.Details.Fields)
	case audit.AgentCreated:
		tokenSet, _ := e.Detail["tokenSet"].(bool)
		enabled, ok := e.Detail["enabled"].(bool)
		out.Details = audit.Details{TokenSet: tokenSet, Disabled: ok && !enabled}
	case audit.AgentUpdated:
		fields, _ := e.Detail["fields"].([]string)
		bulk, _ := e.Detail["bulk"].(bool)
		out.Details = audit.Details{Fields: fields, Bulk: bulk}
	case audit.AgentDeleted:
		bulk, _ := e.Detail["bulk"].(bool)
		out.Details = audit.Details{Bulk: bulk}
	case audit.AgentsImported:
		format, _ := e.Detail["format"].(string)
		created, updated, skipped := count(e.Detail["created"]), count(e.Detail["updated"]), count(e.Detail["skipped"])
		conflict, _ := e.Detail["onConflict"].(string)
		out.Details = audit.Details{Format: format, Created: created, Updated: updated, Skipped: skipped, OnConflict: conflict}
	case audit.AgentsExported:
		out.Details = audit.Details{Records: count(e.Detail["agents"])}
	}
	return out
}

// count reads a handler's count, an int or an int64.
func count(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	}
	return 0
}

// listAuditEventsRoute is the audit log as the generated server registers it.
const listAuditEventsRoute = http.MethodGet + " " + BaseURL + "/audit-events"

// AuditProvider returns the audit log, or nil while the store has not
// opened; the operation then answers 503.
type AuditProvider func() store.Audit

type auditHandlers struct {
	src AuditProvider
	log *slog.Logger
}

func (h auditHandlers) routes() map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{listAuditEventsRoute: h.list}
}

const auditCursorPrefix = "a1."

// auditCursor is the position after an event. It only marks a place in a
// list the caller may read in full, so it is encoded, not signed.
func auditCursor(e store.AuditEvent) string {
	return auditCursorPrefix + base64.RawURLEncoding.EncodeToString([]byte(e.At.UTC().Format(time.RFC3339Nano)+"|"+e.ID))
}

func parseAuditCursor(c string) (store.AuditPosition, bool) {
	rest, ok := strings.CutPrefix(c, auditCursorPrefix)
	if !ok {
		return store.AuditPosition{}, false
	}
	b, err := base64.RawURLEncoding.DecodeString(rest)
	if err != nil {
		return store.AuditPosition{}, false
	}
	at, id, ok := strings.Cut(string(b), "|")
	if !ok || !auditIDPattern.MatchString(id) {
		return store.AuditPosition{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return store.AuditPosition{}, false
	}
	return store.AuditPosition{At: t, ID: id}, true
}

var auditIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

var auditTargetKinds = []string{audit.TargetUser, audit.TargetSession, audit.TargetToken, audit.TargetSettings, audit.TargetAgent}

// list answers one page of the audit log, newest first, with the filters
// of the query.
func (h auditHandlers) list(w http.ResponseWriter, r *http.Request) {
	events := h.src()
	if events == nil {
		writeUnavailable(w, r, h.log, errors.New("audit log is not ready"))
		return
	}
	q, field := auditQuery(r)
	switch field {
	case "":
	case "cursor":
		writeError(w, r, http.StatusBadRequest, codeCursorInvalid, "The cursor is not one this list issued.", nil)
		return
	default:
		invalidField(w, r, http.StatusBadRequest, field, "The "+field+" parameter is not valid.")
		return
	}
	limit := q.Limit
	q.Limit++
	page, err := events.List(r.Context(), q)
	if err != nil {
		if errors.Is(err, store.ErrUnavailable) {
			writeUnavailable(w, r, h.log, err)
			return
		}
		h.log.ErrorContext(r.Context(), "list audit events failed", "request_id", RequestIDFrom(r.Context()), "error", err)
		writeInternalError(w, r)
		return
	}
	out := gen.AuditEventPage{NextCursor: nullable.NewNullNullable[gen.NextCursor]()}
	if len(page) > limit {
		page = page[:limit]
		out.NextCursor = nullable.NewNullableWithValue(auditCursor(page[len(page)-1]))
	}
	out.Items = make([]gen.AuditEvent, 0, len(page))
	for _, e := range page {
		out.Items = append(out.Items, auditEventJSON(e))
	}
	writeJSON(w, http.StatusOK, out)
}

// auditQuery reads the query, or names the parameter that is not valid.
func auditQuery(r *http.Request) (store.AuditQuery, string) {
	v := r.URL.Query()
	q := store.AuditQuery{Limit: defaultPageSize}
	if s := v.Get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > maxPageSize {
			return q, "limit"
		}
		q.Limit = n
	}
	if c := v.Get("cursor"); c != "" {
		pos, ok := parseAuditCursor(c)
		if !ok {
			return q, "cursor"
		}
		q.Before = &pos
	}
	for _, f := range []struct {
		name string
		dst  *string
	}{{"actorId", &q.ActorID}, {"targetId", &q.TargetID}} {
		if s := v.Get(f.name); s != "" {
			if !auditIDPattern.MatchString(s) {
				return q, f.name
			}
			*f.dst = s
		}
	}
	if s := v.Get("action"); s != "" {
		if !audit.Known(audit.Action(s)) {
			return q, "action"
		}
		q.Action = s
	}
	if s := v.Get("targetKind"); s != "" {
		if !slices.Contains(auditTargetKinds, s) {
			return q, "targetKind"
		}
		q.TargetKind = s
	}
	for _, f := range []struct {
		name string
		dst  **time.Time
	}{{"from", &q.From}, {"to", &q.To}} {
		if s := v.Get(f.name); s != "" {
			t, err := time.Parse(time.RFC3339Nano, s)
			if err != nil {
				return q, f.name
			}
			*f.dst = &t
		}
	}
	return q, ""
}

// auditEventJSON is an event as the contract has it. Details are read back
// through audit.Details, so only its typed fields can ever be answered.
func auditEventJSON(e store.AuditEvent) gen.AuditEvent {
	out := gen.AuditEvent{
		Id: e.ID, At: apitime.New(e.At), ActorKind: gen.AuditEventActorKind(e.ActorKind),
		Action: gen.AuditAction(e.Action), Outcome: gen.AuditEventOutcome(e.Outcome),
		ActorId: optional(e.ActorID), TargetId: optional(e.TargetID), RequestId: optional(e.RequestID),
		IpPrefix:   optional(e.IPPrefix),
		TargetKind: nullable.NewNullNullable[string](),
	}
	if e.TargetKind != "" {
		out.TargetKind = nullable.NewNullableWithValue(e.TargetKind)
	}
	var d audit.Details
	_ = json.Unmarshal(e.Details, &d) // written by this server; other keys are dropped
	out.Details = gen.AuditDetails{
		Permissions: words[gen.Permission](d.Permissions), Scopes: words[gen.Permission](d.Scopes),
		AgentIds: words[gen.Id](d.AgentIDs), Fields: words[string](d.Fields),
		AllAgents: ifSet(d.AllAgents, d.AllAgents), ExpiresInDays: ifSet(d.ExpiresInDays, d.ExpiresInDays != 0),
		Suppressed: ifSet(d.Suppressed, d.Suppressed != 0),
		Role:       ifSet(gen.Role(d.Role), d.Role != ""), OldRole: ifSet(gen.Role(d.OldRole), d.OldRole != ""),
		Method:  ifSet(gen.AuditDetailsMethod(d.Method), d.Method != ""),
		Reason:  ifSet(gen.AuditDetailsReason(d.Reason), d.Reason != ""),
		Client:  ifSet(gen.AuditDetailsClient(d.Client), d.Client != ""),
		Scope:   ifSet(gen.AuditDetailsScope(d.Scope), d.Scope != ""),
		UserId:  ifSet(d.UserID, d.UserID != ""),
		Format:  ifSet(gen.AuditDetailsFormat(d.Format), d.Format != ""),
		Records: ifSet(d.Records, d.Records != 0), Truncated: ifSet(d.Truncated, d.Truncated),
		Filters: words[string](d.Filters), QueryStrings: ifSet(d.QueryStrings, d.QueryStrings),
		TokenSet: ifSet(d.TokenSet, d.TokenSet), Disabled: ifSet(d.Disabled, d.Disabled), Bulk: ifSet(d.Bulk, d.Bulk),
		Created: ifSet(d.Created, d.Created != 0), Updated: ifSet(d.Updated, d.Updated != 0),
		Skipped:    ifSet(d.Skipped, d.Skipped != 0),
		OnConflict: ifSet(gen.AuditDetailsOnConflict(d.OnConflict), d.OnConflict != ""),
	}
	return out
}

func optional(s string) nullable.Nullable[string] {
	if s == "" {
		return nullable.NewNullNullable[string]()
	}
	return nullable.NewNullableWithValue(s)
}

func ifSet[T any](v T, set bool) *T {
	if !set {
		return nil
	}
	return &v
}

func words[T ~string](vs []string) *[]T {
	if len(vs) == 0 {
		return nil
	}
	out := make([]T, len(vs))
	for i, v := range vs {
		out[i] = T(v)
	}
	return &out
}

// accessEntries are the audit entries of a change of a user's access from
// old to next: one grant.added for what it adds and one grant.removed for
// what it takes away, each with the permissions and agents involved.
func accessEntries(userID string, old, next store.UserAccess) []audit.Entry {
	added := audit.Details{
		Permissions: missing(next.Grants, old.Grants), AgentIDs: missing(next.AgentIDs, old.AgentIDs),
		AllAgents: next.AllAgents && !old.AllAgents,
	}
	removed := audit.Details{
		Permissions: missing(old.Grants, next.Grants), AgentIDs: missing(old.AgentIDs, next.AgentIDs),
		AllAgents: old.AllAgents && !next.AllAgents,
	}
	var out []audit.Entry
	if len(added.Permissions) > 0 || len(added.AgentIDs) > 0 || added.AllAgents {
		out = append(out, audit.Entry{Action: audit.GrantAdded, TargetID: userID, Details: added})
	}
	if len(removed.Permissions) > 0 || len(removed.AgentIDs) > 0 || removed.AllAgents {
		out = append(out, audit.Entry{Action: audit.GrantRemoved, TargetID: userID, Details: removed})
	}
	return out
}

// missing returns the values of a that b lacks, sorted.
func missing(a, b []string) []string {
	var out []string
	for _, v := range a {
		if !slices.Contains(b, v) && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	slices.Sort(out)
	return out
}
