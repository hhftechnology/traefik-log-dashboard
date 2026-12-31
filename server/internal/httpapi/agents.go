package httpapi

import (
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/oapi-codegen/nullable"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/agents"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/apitime"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/auth"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/policy"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// Error codes of agent management. The contract's set is open.
const (
	codeAgentEnvManaged = "agent_env_managed"
	codeAgentsEnvOnly   = "agents_env_only"
	codeAgentURLExists  = "agent_url_exists"
)

// Agent routes as the generated server registers them.
const (
	listAgentsRoute        = http.MethodGet + " " + BaseURL + "/agents"
	createAgentRoute       = http.MethodPost + " " + BaseURL + "/agents"
	bulkAgentsRoute        = http.MethodPost + " " + BaseURL + "/agents/bulk"
	importAgentsRoute      = http.MethodPost + " " + BaseURL + "/agents/import"
	exportAgentsRoute      = http.MethodGet + " " + BaseURL + "/agents/export"
	getAgentRoute          = http.MethodGet + " " + BaseURL + "/agents/{agentId}"
	updateAgentRoute       = http.MethodPatch + " " + BaseURL + "/agents/{agentId}"
	deleteAgentRoute       = http.MethodDelete + " " + BaseURL + "/agents/{agentId}"
	getAgentSelectionRoute = http.MethodGet + " " + BaseURL + "/me/agent-selection"
	putAgentSelectionRoute = http.MethodPut + " " + BaseURL + "/me/agent-selection"
)

// agentsCursorPrefix marks a cursor of the agent list.
const agentsCursorPrefix = "ag1_"

// Messages of agent management.
const (
	agentNotFoundMessage   = "No such agent."
	agentEnvManagedMessage = "This agent is defined by environment variables and can't be changed here."
	agentsEnvOnlyMessage   = "Agents are managed only by environment variables."
	agentURLExistsMessage  = "Another agent already has this URL."
	agentForbiddenMessage  = "You don't have access to one of these agents."
)

// AgentsProvider returns the agent service, or nil while the store has not
// opened; the API then answers 503.
type AgentsProvider func() *agents.Service

// agentHandlers serves agent registrations and each user's selection.
// Tokens are write-only: no answer ever holds one, only tokenSet. Every
// change, import and export is audited, with field names only, never a
// token. The embedded interface is nil: only the methods below are routed
// to it.
type agentHandlers struct {
	gen.ServerInterface
	svc   AgentsProvider
	log   *slog.Logger
	audit AuditFunc
}

func (h agentHandlers) record(r *http.Request, action, target string, detail map[string]any) {
	if h.audit != nil {
		h.audit(r.Context(), AuditEvent{Action: action, Actor: callerID(r), Target: target, Detail: detail})
	}
}

func (h agentHandlers) routes() map[string]http.HandlerFunc {
	wrapper := &gen.ServerInterfaceWrapper{Handler: h, ErrorHandlerFunc: writeRequestError}
	return map[string]http.HandlerFunc{
		listAgentsRoute:        wrapper.ListAgents,
		createAgentRoute:       wrapper.CreateAgent,
		bulkAgentsRoute:        wrapper.BulkAgents,
		importAgentsRoute:      wrapper.ImportAgents,
		exportAgentsRoute:      wrapper.ExportAgents,
		getAgentRoute:          wrapper.GetAgent,
		updateAgentRoute:       wrapper.UpdateAgent,
		deleteAgentRoute:       wrapper.DeleteAgent,
		getAgentSelectionRoute: wrapper.GetAgentSelection,
		putAgentSelectionRoute: wrapper.PutAgentSelection,
	}
}

// service returns the agent service and the caller's subject, or answers
// the request itself and returns nil.
func (h agentHandlers) service(w http.ResponseWriter, r *http.Request) (*agents.Service, policy.Subject) {
	sub, ok := policy.FromContext(r.Context())
	if !ok {
		writeError(w, r, http.StatusForbidden, codeForbidden, "You don't have permission for this.", nil)
		return nil, sub
	}
	svc := h.svc()
	if svc == nil {
		writeUnavailable(w, r, h.log, errors.New("agent registry is not ready"))
		return nil, sub
	}
	return svc, sub
}

// failure answers an error of the agent service.
func (h agentHandlers) failure(w http.ResponseWriter, r *http.Request, what string, err error) {
	var fe *agents.FieldError
	switch {
	case errors.As(err, &fe):
		writeError(w, r, http.StatusUnprocessableEntity, codeValidationFailed, "The "+fe.Field+" "+fe.Reason+".",
			map[string]any{"field": fe.Field})
	case errors.Is(err, agents.ErrEnvOnly):
		writeError(w, r, http.StatusConflict, codeAgentsEnvOnly, agentsEnvOnlyMessage, nil)
	case errors.Is(err, store.ErrImmutable):
		writeError(w, r, http.StatusConflict, codeAgentEnvManaged, agentEnvManagedMessage, nil)
	case errors.Is(err, store.ErrNotFound):
		writeError(w, r, http.StatusNotFound, codeNotFound, agentNotFoundMessage, nil)
	case errors.Is(err, store.ErrConflict):
		writeError(w, r, http.StatusConflict, codeAgentURLExists, agentURLExistsMessage, map[string]any{"field": "url"})
	case errors.Is(err, store.ErrInvalid):
		writeError(w, r, http.StatusUnprocessableEntity, codeValidationFailed, "The body is not valid.", nil)
	case errors.Is(err, store.ErrUnavailable):
		writeUnavailable(w, r, h.log, err)
	default:
		h.log.ErrorContext(r.Context(), what+" failed", "request_id", RequestIDFrom(r.Context()), "error", err)
		writeInternalError(w, r)
	}
}

// agentsCursor is the position after an agent's number. It only marks a
// place in a list the caller may read, so it is encoded, not signed.
func agentsCursor(number int64) string {
	return agentsCursorPrefix + base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(number, 10)))
}

func parseAgentsCursor(c string) (int64, bool) {
	rest, ok := strings.CutPrefix(c, agentsCursorPrefix)
	if !ok {
		return 0, false
	}
	b, err := base64.RawURLEncoding.DecodeString(rest)
	if err != nil {
		return 0, false
	}
	n, err := strconv.ParseInt(string(b), 10, 64)
	return n, err == nil && n >= 0
}

// ListAgents serves the agents the caller may see, ordered by number.
func (h agentHandlers) ListAgents(w http.ResponseWriter, r *http.Request, p gen.ListAgentsParams) {
	svc, sub := h.service(w, r)
	if svc == nil {
		return
	}
	limit := defaultPageSize
	if p.Limit != nil {
		if *p.Limit < 1 || *p.Limit > maxPageSize {
			invalidField(w, r, http.StatusBadRequest, "limit", "limit must be 1 to 1000.")
			return
		}
		limit = *p.Limit
	}
	var after int64
	if p.Cursor != nil {
		var ok bool
		if after, ok = parseAgentsCursor(*p.Cursor); !ok {
			writeError(w, r, http.StatusBadRequest, codeCursorInvalid, "The cursor is not one this list issued.", nil)
			return
		}
	}
	list, err := svc.List(r.Context())
	if err != nil {
		h.failure(w, r, "list agents", err)
		return
	}
	page := gen.AgentPage{Items: []gen.Agent{}, NextCursor: nullable.NewNullNullable[gen.NextCursor]()}
	var last int64
	for _, a := range list {
		if a.Number <= after || !sub.SeesAgent(a.ID) {
			continue
		}
		if len(page.Items) == limit {
			page.NextCursor = nullable.NewNullableWithValue(agentsCursor(last))
			break
		}
		page.Items = append(page.Items, agentJSON(a))
		last = a.Number
	}
	writeJSON(w, http.StatusOK, page)
}

// CreateAgent registers an agent.
func (h agentHandlers) CreateAgent(w http.ResponseWriter, r *http.Request, _ gen.CreateAgentParams) {
	svc, _ := h.service(w, r)
	if svc == nil {
		return
	}
	var body gen.AgentCreate
	if !decode(w, r, &body) {
		return
	}
	a, err := svc.Create(r.Context(), inputOf(body))
	if err != nil {
		h.failure(w, r, "create agent", err)
		return
	}
	h.record(r, "agent.created", a.ID, map[string]any{"tokenSet": a.HasToken, "enabled": a.Enabled})
	writeJSON(w, http.StatusCreated, agentJSON(a))
}

func inputOf(body gen.AgentCreate) agents.Input {
	in := agents.Input{Name: body.Name, URL: body.Url, Token: body.Token, Enabled: body.Enabled}
	if v, err := body.Description.Get(); err == nil {
		in.Description = &v
	}
	return in
}

// GetAgent serves one agent; authorize has checked the caller may see it.
func (h agentHandlers) GetAgent(w http.ResponseWriter, r *http.Request, id gen.AgentIdPath, _ gen.GetAgentParams) {
	svc, _ := h.service(w, r)
	if svc == nil {
		return
	}
	a, err := svc.Get(r.Context(), id)
	if err != nil {
		h.failure(w, r, "read agent", err)
		return
	}
	writeJSON(w, http.StatusOK, agentJSON(a))
}

// UpdateAgent changes a registered agent.
func (h agentHandlers) UpdateAgent(w http.ResponseWriter, r *http.Request, id gen.AgentIdPath, _ gen.UpdateAgentParams) {
	svc, _ := h.service(w, r)
	if svc == nil {
		return
	}
	var body gen.AgentUpdate
	if !decode(w, r, &body) {
		return
	}
	c := agents.Change{Name: body.Name, URL: body.Url, Enabled: body.Enabled}
	if body.Token.IsSpecified() {
		c.SetToken = true
		if v, err := body.Token.Get(); err == nil {
			c.Token = &v
		}
	}
	if body.Description.IsSpecified() {
		c.SetDescription = true
		if v, err := body.Description.Get(); err == nil {
			c.Description = &v
		}
	}
	a, err := svc.Update(r.Context(), id, c)
	if err != nil {
		h.failure(w, r, "change agent", err)
		return
	}
	h.record(r, "agent.updated", a.ID, map[string]any{"fields": changedFields(c)})
	writeJSON(w, http.StatusOK, agentJSON(a))
}

// DeleteAgent removes a registered agent.
func (h agentHandlers) DeleteAgent(w http.ResponseWriter, r *http.Request, id gen.AgentIdPath, _ gen.DeleteAgentParams) {
	svc, _ := h.service(w, r)
	if svc == nil {
		return
	}
	if err := svc.Delete(r.Context(), id); err != nil {
		h.failure(w, r, "delete agent", err)
		return
	}
	h.record(r, "agent.deleted", id, nil)
	w.WriteHeader(http.StatusNoContent)
}

// bulkItem is one entry of AgentBulkResult.
type bulkItem = struct {
	AgentId gen.Id                           `json:"agentId"`
	Error   nullable.Nullable[gen.ErrorCode] `json:"error"`
	Ok      bool                             `json:"ok"`
}

// BulkAgents enables, disables or deletes several agents. Every agent
// named must be one the caller may see, before anything is changed.
func (h agentHandlers) BulkAgents(w http.ResponseWriter, r *http.Request, _ gen.BulkAgentsParams) {
	svc, sub := h.service(w, r)
	if svc == nil {
		return
	}
	var body gen.AgentBulkRequest
	if !decode(w, r, &body) {
		return
	}
	if !body.Action.Valid() {
		invalidField(w, r, http.StatusUnprocessableEntity, "action", "action must be enable, disable or delete.")
		return
	}
	if !validAgentIDs(body.AgentIds, 1, store.MaxBulk) {
		invalidField(w, r, http.StatusUnprocessableEntity, "agentIds", "agentIds must be 1 to 100 distinct agent IDs.")
		return
	}
	for _, id := range body.AgentIds {
		if !sub.SeesAgent(id) {
			writeError(w, r, http.StatusForbidden, codeForbidden, agentForbiddenMessage, nil)
			return
		}
	}
	out, err := svc.Bulk(r.Context(), store.BulkAction(body.Action), body.AgentIds)
	if err != nil {
		h.failure(w, r, "bulk agent action", err)
		return
	}
	res := gen.AgentBulkResult{Items: make([]bulkItem, 0, len(out))}
	for _, o := range out {
		if o.Err == nil {
			if body.Action == gen.Delete {
				h.record(r, "agent.deleted", o.ID, map[string]any{"bulk": true})
			} else {
				h.record(r, "agent.updated", o.ID, map[string]any{"bulk": true, "fields": []string{"enabled"}})
			}
		}
		item := bulkItem{AgentId: o.ID, Ok: o.Err == nil, Error: nullable.NewNullNullable[gen.ErrorCode]()}
		if o.Err != nil {
			item.Error = nullable.NewNullableWithValue(errorCodeOf(o.Err))
		}
		res.Items = append(res.Items, item)
	}
	writeJSON(w, http.StatusOK, res)
}

// errorCodeOf is the code of one item's failure in a bulk or import
// result.
func errorCodeOf(err error) gen.ErrorCode {
	switch {
	case errors.Is(err, agents.ErrEnvOnly):
		return codeAgentsEnvOnly
	case errors.Is(err, store.ErrImmutable):
		return codeAgentEnvManaged
	case errors.Is(err, store.ErrNotFound):
		return codeNotFound
	case errors.Is(err, store.ErrConflict):
		return codeAgentURLExists
	case errors.Is(err, store.ErrInvalid):
		return codeValidationFailed
	}
	return codeInternal
}

// importMessage says why an import entry was skipped, without its token.
func importMessage(err error) string {
	var fe *agents.FieldError
	switch {
	case errors.As(err, &fe):
		return "The " + fe.Field + " " + fe.Reason + "."
	case errors.Is(err, store.ErrImmutable):
		return "An agent defined by environment variables has this URL."
	case errors.Is(err, store.ErrConflict):
		return "A registered agent or an earlier entry has this URL."
	}
	return "The entry is not valid."
}

// importSkip is one entry of AgentImportResult.skipped.
type importSkip = struct {
	AgentId *gen.Id       `json:"agentId,omitempty"`
	Error   gen.ErrorCode `json:"error"`
	Index   int64         `json:"index"`
	Message string        `json:"message"`
}

// ImportAgents registers agents from an export or the v3 browser list.
// Each entry that is not created or replaced is reported, never dropped.
func (h agentHandlers) ImportAgents(w http.ResponseWriter, r *http.Request, _ gen.ImportAgentsParams) {
	svc, _ := h.service(w, r)
	if svc == nil {
		return
	}
	var body gen.AgentImportRequest
	if !decode(w, r, &body) {
		return
	}
	if !body.Format.Valid() {
		invalidField(w, r, http.StatusUnprocessableEntity, "format", "format must be v4 or v3-browser.")
		return
	}
	var o store.ImportOptions
	if body.OnConflict != nil {
		if !body.OnConflict.Valid() {
			invalidField(w, r, http.StatusUnprocessableEntity, "onConflict", "onConflict must be skip or replace.")
			return
		}
		o.Replace = *body.OnConflict == gen.AgentImportRequestOnConflictReplace
	}
	if body.DryRun != nil {
		o.DryRun = *body.DryRun
	}
	entries := make([]agents.Input, len(body.Agents))
	for i, a := range body.Agents {
		entries[i] = inputOf(a)
	}
	out, err := svc.Import(r.Context(), entries, o)
	if err != nil {
		h.failure(w, r, "import agents", err)
		return
	}
	var updated int64
	res := gen.AgentImportResult{DryRun: &o.DryRun, Updated: &updated, Skipped: make([]importSkip, 0)}
	for _, e := range out {
		switch {
		case e.Err == nil && e.Replaced:
			updated++
		case e.Err == nil:
			res.Created++
		default:
			item := importSkip{Error: errorCodeOf(e.Err), Index: int64(e.Index), Message: importMessage(e.Err)}
			if e.ID != "" {
				id := e.ID
				item.AgentId = &id
			}
			res.Skipped = append(res.Skipped, item)
		}
	}
	if !o.DryRun {
		h.record(r, "agent.imported", "agents", map[string]any{"format": string(body.Format), "created": res.Created,
			"updated": updated, "skipped": len(res.Skipped), "onConflict": map[bool]string{true: "replace", false: "skip"}[o.Replace]})
	}
	writeJSON(w, http.StatusOK, res)
}

// exportEntry is one entry of AgentExport.
type exportEntry = struct {
	Description nullable.Nullable[string] `json:"description"`
	Enabled     bool                      `json:"enabled"`
	Name        string                    `json:"name"`
	Url         string                    `json:"url"`
}

// ExportAgents serves the registered agents the caller may see in the
// import format, ordered by number, without tokens.
func (h agentHandlers) ExportAgents(w http.ResponseWriter, r *http.Request, _ gen.ExportAgentsParams) {
	svc, sub := h.service(w, r)
	if svc == nil {
		return
	}
	list, err := svc.Export(r.Context())
	if err != nil {
		h.failure(w, r, "export agents", err)
		return
	}
	out := gen.AgentExport{Format: gen.AgentExportFormat("v4"), ExportedAt: apitime.New(time.Now()), Agents: make([]exportEntry, 0, len(list))}
	for _, a := range list {
		if sub.SeesAgent(a.ID) {
			out.Agents = append(out.Agents, exportEntry{Description: descriptionJSON(a.Description), Enabled: a.Enabled, Name: a.Name, Url: a.URL})
		}
	}
	h.record(r, "agent.exported", "agents", map[string]any{"agents": len(out.Agents)})
	writeJSON(w, http.StatusOK, out)
}

// changedFields names the fields an update sets, never their values.
func changedFields(c agents.Change) []string {
	var out []string
	for _, f := range []struct {
		name string
		set  bool
	}{{"name", c.Name != nil}, {"url", c.URL != nil}, {"token", c.SetToken}, {"enabled", c.Enabled != nil},
		{"description", c.SetDescription}} {
		if f.set {
			out = append(out, f.name)
		}
	}
	return out
}

// GetAgentSelection serves the caller's selection, without agents it may
// no longer see.
func (h agentHandlers) GetAgentSelection(w http.ResponseWriter, r *http.Request, _ gen.GetAgentSelectionParams) {
	svc, sub := h.service(w, r)
	if svc == nil {
		return
	}
	p, ok := auth.FromContext(r.Context())
	if !ok || p.ID == "" {
		writeError(w, r, http.StatusUnauthorized, codeUnauthorized, "Sign in first.", nil)
		return
	}
	sel, set, err := svc.GetSelection(r.Context(), p.ID)
	if err != nil {
		h.failure(w, r, "read agent selection", err)
		return
	}
	writeJSON(w, http.StatusOK, selectionJSON(sel, set, sub))
}

// PutAgentSelection replaces the caller's selection. Every agent named
// must be one the caller may see.
func (h agentHandlers) PutAgentSelection(w http.ResponseWriter, r *http.Request, _ gen.PutAgentSelectionParams) {
	svc, sub := h.service(w, r)
	if svc == nil {
		return
	}
	p, ok := auth.FromContext(r.Context())
	if !ok || p.ID == "" {
		writeError(w, r, http.StatusUnauthorized, codeUnauthorized, "Sign in first.", nil)
		return
	}
	var body gen.AgentSelectionUpdate
	if !decode(w, r, &body) {
		return
	}
	if body.AgentIds == nil || !validAgentIDs(body.AgentIds, 0, store.MaxSelection) {
		invalidField(w, r, http.StatusUnprocessableEntity, "agentIds", "agentIds must be at most 100 distinct agent IDs.")
		return
	}
	for _, id := range body.AgentIds {
		if !sub.SeesAgent(id) {
			writeError(w, r, http.StatusForbidden, codeForbidden, agentForbiddenMessage, nil)
			return
		}
	}
	sel, err := svc.SetSelection(r.Context(), p.ID, body.AgentIds)
	if errors.Is(err, store.ErrNotFound) {
		// Only a caller who sees every agent gets here with an unknown ID.
		invalidField(w, r, http.StatusUnprocessableEntity, "agentIds", "agentIds names an agent that does not exist.")
		return
	}
	if err != nil {
		h.failure(w, r, "set agent selection", err)
		return
	}
	writeJSON(w, http.StatusOK, selectionJSON(sel, true, sub))
}

func selectionJSON(sel store.AgentSelection, set bool, sub policy.Subject) gen.AgentSelection {
	out := gen.AgentSelection{AgentIds: []gen.Id{}, UpdatedAt: nullable.NewNullNullable[gen.Timestamp]()}
	for _, id := range sel.AgentIDs {
		if sub.SeesAgent(id) {
			out.AgentIds = append(out.AgentIds, id)
		}
	}
	if set {
		out.UpdatedAt = nullable.NewNullableWithValue(apitime.New(sel.UpdatedAt))
	}
	return out
}

// validAgentIDs reports whether ids are least to most distinct IDs of the
// contract's form.
func validAgentIDs(ids []string, least, most int) bool {
	if len(ids) < least || len(ids) > most {
		return false
	}
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if !agentIDPattern.MatchString(id) || len(id) > 64 || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

// agentJSON is the contract's Agent. It never holds the token.
func agentJSON(a store.Agent) gen.Agent {
	tokenSet := a.HasToken
	out := gen.Agent{
		Id:            a.ID,
		Name:          a.Name,
		Url:           a.URL,
		Enabled:       a.Enabled,
		Source:        gen.Dashboard,
		Description:   descriptionJSON(a.Description),
		TokenSet:      &tokenSet,
		Status:        gen.AgentStatusUnknown,
		LastCheckedAt: nullable.NewNullNullable[gen.Timestamp](),
		CreatedAt:     apitime.New(a.CreatedAt),
		UpdatedAt:     apitime.New(a.UpdatedAt),
	}
	if a.Source == store.SourceEnv {
		out.Source = gen.Environment
	}
	switch s := gen.AgentStatus(a.Status); s {
	case gen.AgentStatusOnline, gen.AgentStatusOffline, gen.AgentStatusUnauthorized:
		out.Status = s
		if a.LastSeen != nil {
			out.LastCheckedAt = nullable.NewNullableWithValue(apitime.New(*a.LastSeen))
		}
	}
	return out
}

func descriptionJSON(d string) nullable.Nullable[string] {
	if d == "" {
		return nullable.NewNullNullable[string]()
	}
	return nullable.NewNullableWithValue(d)
}
