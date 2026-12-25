package httpapi

import (
	"context"
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/oapi-codegen/nullable"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/alerts"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/apitime"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/delivery"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/policy"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// Alert routes as the generated server registers them.
const (
	listAlertRulesRoute  = http.MethodGet + " " + BaseURL + "/alerts/rules"
	createAlertRuleRoute = http.MethodPost + " " + BaseURL + "/alerts/rules"
	getAlertRuleRoute    = http.MethodGet + " " + BaseURL + "/alerts/rules/{ruleId}"
	updateAlertRuleRoute = http.MethodPatch + " " + BaseURL + "/alerts/rules/{ruleId}"
	deleteAlertRuleRoute = http.MethodDelete + " " + BaseURL + "/alerts/rules/{ruleId}"
	testAlertRuleRoute   = http.MethodPost + " " + BaseURL + "/alerts/rules/{ruleId}/test"
	createAlertRunRoute  = http.MethodPost + " " + BaseURL + "/alerts/runs"
	getAlertRunRoute     = http.MethodGet + " " + BaseURL + "/alerts/runs/{runId}"
)

// codeAlertRunInProgress answers a run asked for while another is queued
// or running (decision P6).
const codeAlertRunInProgress = "alert_run_in_progress"

// codeCursorExpired answers a cursor whose rule was deleted.
const codeCursorExpired = "cursor_expired"

// AlertsService is what the alert operations need: the store, the
// scheduler that measures rules and the channels that send notifications.
type AlertsService struct {
	Store     store.Store
	Scheduler *alerts.Scheduler
	// Channels seals destination secrets and sends test messages; nil
	// leaves the destination operations answering 503.
	Channels *delivery.Channels
	// Now returns the current time; nil means time.Now.
	Now func() time.Time
	// HistoryRetention returns how long alert history is kept, which a
	// history request without from reaches back; nil means 90 days.
	HistoryRetention func(ctx context.Context) (time.Duration, error)
}

func (s *AlertsService) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// AlertsProvider returns the alerts service, or nil while the store has
// not opened; the API then answers 503.
type AlertsProvider func() *AlertsService

type alertHandlers struct {
	svc AlertsProvider
	log *slog.Logger
}

func (h alertHandlers) routes() map[string]http.HandlerFunc {
	return map[string]http.HandlerFunc{
		listAlertRulesRoute:  h.list,
		createAlertRuleRoute: h.create,
		getAlertRuleRoute:    h.get,
		updateAlertRuleRoute: h.update,
		deleteAlertRuleRoute: h.remove,
		testAlertRuleRoute:   h.test,
		createAlertRunRoute:  h.createRun,
		getAlertRunRoute:     h.getRun,
	}
}

func (h alertHandlers) service(w http.ResponseWriter, r *http.Request) (*AlertsService, policy.Subject, bool) {
	svc := h.svc()
	if svc == nil {
		writeUnavailable(w, r, h.log, errors.New("alerts are not ready"))
		return nil, policy.Subject{}, false
	}
	sub, ok := policy.FromContext(r.Context())
	if !ok {
		writeError(w, r, http.StatusUnauthorized, codeUnauthorized, "Sign in first.", nil)
		return nil, sub, false
	}
	return svc, sub, true
}

// sees reports whether the subject may see a rule: one on an agent it
// sees, or one over every agent.
func sees(sub policy.Subject, rule store.Rule) bool {
	return rule.AgentID == "" || sub.SeesAgent(rule.AgentID)
}

// mayChange reports whether the subject may create, change or run a rule
// on agentID: an agent it sees, or, for a rule over every agent, every
// agent.
func mayChange(sub policy.Subject, agentID string) bool {
	if agentID == "" {
		return sub.SeesEveryAgent()
	}
	return sub.SeesAgent(agentID)
}

func agentForbidden(w http.ResponseWriter, r *http.Request) {
	writeError(w, r, http.StatusForbidden, codeForbidden, "You don't have access to this agent.", nil)
}

func (h alertHandlers) failure(w http.ResponseWriter, r *http.Request, what string, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, r, http.StatusNotFound, codeNotFound, "No such "+what+".", nil)
	case errors.Is(err, store.ErrUnavailable), errors.Is(err, context.DeadlineExceeded):
		writeUnavailable(w, r, h.log, err)
	default:
		h.log.ErrorContext(r.Context(), "alerts: "+what, "error", err)
		writeError(w, r, http.StatusInternalServerError, codeInternal, "Something went wrong.", nil)
	}
}

const ruleCursorPrefix = "r1."

func (h alertHandlers) list(w http.ResponseWriter, r *http.Request) {
	svc, sub, ok := h.service(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	limit := defaultPageSize
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxPageSize {
			invalidField(w, r, http.StatusBadRequest, "limit", "limit must be 1 to 1000.")
			return
		}
		limit = n
	}
	after := ""
	if c := q.Get("cursor"); c != "" {
		rest, ok := strings.CutPrefix(c, ruleCursorPrefix)
		b, err := base64.RawURLEncoding.DecodeString(rest)
		if !ok || err != nil || len(b) == 0 {
			writeError(w, r, http.StatusBadRequest, codeCursorInvalid, "The cursor is not one this list issued.", nil)
			return
		}
		after = string(b)
	}
	rules, err := svc.Store.AlertRules().List(r.Context())
	if err != nil {
		h.failure(w, r, "rule", err)
		return
	}
	if after != "" {
		i := slices.IndexFunc(rules, func(x store.Rule) bool { return x.ID == after })
		if i < 0 {
			writeError(w, r, http.StatusConflict, codeCursorExpired, "The rule the cursor points to was deleted; start the list again.", nil)
			return
		}
		rules = rules[i+1:]
	}
	page := gen.AlertRulePage{Items: []gen.AlertRule{}, NextCursor: nullable.NewNullNullable[gen.NextCursor]()}
	for _, rule := range rules {
		if !sees(sub, rule) {
			continue
		}
		if len(page.Items) == limit {
			last := page.Items[len(page.Items)-1].Id
			page.NextCursor = nullable.NewNullableWithValue(ruleCursorPrefix + base64.RawURLEncoding.EncodeToString([]byte(last)))
			break
		}
		out, err := h.ruleJSON(r.Context(), svc, sub, rule)
		if err != nil {
			h.failure(w, r, "rule", err)
			return
		}
		page.Items = append(page.Items, out)
	}
	writeJSON(w, http.StatusOK, page)
}

func (h alertHandlers) get(w http.ResponseWriter, r *http.Request) {
	svc, sub, ok := h.service(w, r)
	if !ok {
		return
	}
	rule, ok := h.load(w, r, svc, sub)
	if !ok {
		return
	}
	h.answer(w, r, svc, sub, http.StatusOK, rule)
}

// load reads the rule in the path and checks the subject may see it.
func (h alertHandlers) load(w http.ResponseWriter, r *http.Request, svc *AlertsService, sub policy.Subject) (store.Rule, bool) {
	rule, err := svc.Store.AlertRules().Get(r.Context(), r.PathValue("ruleId"))
	if err != nil {
		h.failure(w, r, "rule", err)
		return rule, false
	}
	if !sees(sub, rule) {
		agentForbidden(w, r)
		return rule, false
	}
	return rule, true
}

func (h alertHandlers) answer(w http.ResponseWriter, r *http.Request, svc *AlertsService, sub policy.Subject, status int, rule store.Rule) {
	out, err := h.ruleJSON(r.Context(), svc, sub, rule)
	if err != nil {
		h.failure(w, r, "rule", err)
		return
	}
	writeJSON(w, status, out)
}

func (h alertHandlers) create(w http.ResponseWriter, r *http.Request) {
	svc, sub, ok := h.service(w, r)
	if !ok {
		return
	}
	var body gen.AlertRuleCreate
	if !decode(w, r, &body) {
		return
	}
	in := store.RuleInput{Name: body.Name, Enabled: true, TriggerType: string(body.TriggerType),
		DestinationIDs: slices.Clone(body.DestinationIds)}
	if body.Description != nil {
		in.Description = *body.Description
	}
	if body.Enabled != nil {
		in.Enabled = *body.Enabled
	}
	if v, err := body.AgentId.Get(); err == nil {
		in.AgentID = v
	}
	if v, err := body.Interval.Get(); err == nil {
		in.Interval = string(v)
	}
	if v, err := body.ScheduleTimeUtc.Get(); err == nil {
		in.ScheduleTimeUTC = v
	}
	if body.WindowMinutes != nil {
		in.SnapshotWindowMinutes = *body.WindowMinutes
	}
	if body.Match != nil {
		in.ConditionOperator = string(*body.Match)
	}
	in.Parameters = parametersIn(body.Parameters)
	if !mayChange(sub, in.AgentID) {
		agentForbidden(w, r)
		return
	}
	in, ok = h.check(w, r, svc, in)
	if !ok {
		return
	}
	rule, err := svc.Store.AlertRules().Create(r.Context(), in)
	if err != nil {
		h.saveFailure(w, r, err)
		return
	}
	h.answer(w, r, svc, sub, http.StatusCreated, rule)
}

func (h alertHandlers) update(w http.ResponseWriter, r *http.Request) {
	svc, sub, ok := h.service(w, r)
	if !ok {
		return
	}
	var body gen.AlertRuleUpdate
	if !decode(w, r, &body) {
		return
	}
	rule, ok := h.load(w, r, svc, sub)
	if !ok {
		return
	}
	if !mayChange(sub, rule.AgentID) {
		agentForbidden(w, r)
		return
	}
	in := store.RuleInput{Name: rule.Name, Description: rule.Description, Enabled: rule.Enabled, AgentID: rule.AgentID,
		DestinationIDs: rule.DestinationIDs, TriggerType: rule.TriggerType, Interval: rule.Interval,
		ScheduleTimeUTC: rule.ScheduleTimeUTC, SnapshotWindowMinutes: rule.SnapshotWindowMinutes,
		ConditionOperator: rule.ConditionOperator, Parameters: rule.Parameters}
	changed := false
	set := func(apply bool, fn func()) {
		if apply {
			fn()
			changed = true
		}
	}
	set(body.Name != nil, func() { in.Name = *body.Name })
	set(body.Description != nil, func() { in.Description = *body.Description })
	set(body.Enabled != nil, func() { in.Enabled = *body.Enabled })
	set(body.AgentId.IsSpecified(), func() { in.AgentID, _ = body.AgentId.Get() })
	set(body.DestinationIds != nil, func() { in.DestinationIDs = slices.Clone(*body.DestinationIds) })
	set(body.TriggerType != nil, func() { in.TriggerType = string(*body.TriggerType) })
	set(body.Interval.IsSpecified(), func() { v, _ := body.Interval.Get(); in.Interval = string(v) })
	set(body.ScheduleTimeUtc.IsSpecified(), func() { in.ScheduleTimeUTC, _ = body.ScheduleTimeUtc.Get() })
	set(body.WindowMinutes != nil, func() { in.SnapshotWindowMinutes = *body.WindowMinutes })
	set(body.Match != nil, func() { in.ConditionOperator = string(*body.Match) })
	set(body.Parameters != nil, func() { in.Parameters = parametersIn(*body.Parameters) })
	if !changed {
		writeError(w, r, http.StatusBadRequest, codeValidationFailed, "The body changes nothing.", nil)
		return
	}
	if body.TriggerType != nil && *body.TriggerType == gen.AlertRuleUpdateTriggerType(store.TriggerDailySummary) &&
		body.WindowMinutes == nil && rule.TriggerType != store.TriggerDailySummary {
		in.SnapshotWindowMinutes = 0 // a rule turned into a daily summary takes the day's window
	}
	if !mayChange(sub, in.AgentID) {
		agentForbidden(w, r)
		return
	}
	in, ok = h.check(w, r, svc, in)
	if !ok {
		return
	}
	rule, err := svc.Store.AlertRules().Update(r.Context(), rule.ID, in)
	if err != nil {
		h.saveFailure(w, r, err)
		return
	}
	h.answer(w, r, svc, sub, http.StatusOK, rule)
}

// check normalizes a rule and confirms its agent and destinations exist.
func (h alertHandlers) check(w http.ResponseWriter, r *http.Request, svc *AlertsService, in store.RuleInput) (store.RuleInput, bool) {
	in, err := alerts.Normalize(in)
	var fe *alerts.FieldError
	if errors.As(err, &fe) {
		invalidField(w, r, http.StatusBadRequest, fe.Field, "The rule is not valid: "+fe.Reason+".")
		return in, false
	}
	if in.AgentID != "" {
		if _, err := svc.Store.Agents().Get(r.Context(), in.AgentID); errors.Is(err, store.ErrNotFound) {
			invalidField(w, r, http.StatusUnprocessableEntity, "agentId", "No such agent.")
			return in, false
		} else if err != nil {
			h.failure(w, r, "agent", err)
			return in, false
		}
	}
	for _, id := range in.DestinationIDs {
		if _, err := svc.Store.Destinations().Get(r.Context(), id); errors.Is(err, store.ErrNotFound) {
			invalidField(w, r, http.StatusUnprocessableEntity, "destinationIds", "No such destination: "+id+".")
			return in, false
		} else if err != nil {
			h.failure(w, r, "destination", err)
			return in, false
		}
	}
	return in, true
}

func (h alertHandlers) saveFailure(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, store.ErrNotFound) {
		// The rule, its agent or a destination went away meanwhile.
		writeError(w, r, http.StatusUnprocessableEntity, codeValidationFailed, "The rule, its agent or a destination no longer exists.", nil)
		return
	}
	h.failure(w, r, "rule", err)
}

func (h alertHandlers) remove(w http.ResponseWriter, r *http.Request) {
	svc, sub, ok := h.service(w, r)
	if !ok {
		return
	}
	rule, ok := h.load(w, r, svc, sub)
	if !ok {
		return
	}
	if !mayChange(sub, rule.AgentID) {
		agentForbidden(w, r)
		return
	}
	if err := svc.Store.AlertRules().Delete(r.Context(), rule.ID); err != nil {
		h.failure(w, r, "rule", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// testAgent is one agent of gen.AlertRuleTestResult.
type testAgent struct {
	AgentID     string             `json:"agentId"`
	WindowStart apitime.Time       `json:"windowStart"`
	WindowEnd   apitime.Time       `json:"windowEnd"`
	Complete    bool               `json:"complete"`
	Status      string             `json:"status"`
	Reason      *string            `json:"reason"`
	Measures    []gen.AlertMeasure `json:"measures"`
}

type testResult struct {
	RuleID      string       `json:"ruleId"`
	EvaluatedAt apitime.Time `json:"evaluatedAt"`
	Triggered   bool         `json:"triggered"`
	Agents      []testAgent  `json:"agents"`
}

func (h alertHandlers) test(w http.ResponseWriter, r *http.Request) {
	svc, sub, ok := h.service(w, r)
	if !ok {
		return
	}
	rule, ok := h.load(w, r, svc, sub)
	if !ok {
		return
	}
	agents := []string{rule.AgentID}
	if rule.AgentID == "" {
		list, err := svc.Store.Agents().List(r.Context())
		if err != nil {
			h.failure(w, r, "agent", err)
			return
		}
		agents = agents[:0]
		for _, a := range list {
			if sub.SeesAgent(a.ID) {
				agents = append(agents, a.ID)
			}
		}
	}
	now := svc.now()
	end := alerts.LatestEnd(rule, now)
	out := testResult{RuleID: rule.ID, EvaluatedAt: apitime.New(now), Agents: []testAgent{}}
	for _, id := range agents {
		res, err := svc.Scheduler.Measure(r.Context(), rule, id, end)
		if err != nil {
			writeUnavailable(w, r, h.log, err)
			return
		}
		a := testAgent{AgentID: id, WindowStart: apitime.New(res.Measured.WindowStart), WindowEnd: apitime.New(end),
			Complete: res.Measured.Complete, Status: res.Status, Measures: measuresJSON(res.Measured.Measures)}
		if res.Reason != "" {
			a.Reason = &res.Reason
		}
		if res.Status == store.AlertBreached || res.Status == store.AlertReported {
			out.Triggered = true
		}
		out.Agents = append(out.Agents, a)
	}
	writeJSON(w, http.StatusOK, out)
}

func (h alertHandlers) createRun(w http.ResponseWriter, r *http.Request) {
	svc, sub, ok := h.service(w, r)
	if !ok {
		return
	}
	var body gen.AlertRunRequest
	if r.ContentLength != 0 && !decode(w, r, &body) {
		return
	}
	var ids []string
	if body.RuleIds != nil {
		ids = slices.Clone(*body.RuleIds)
		if len(ids) == 0 {
			invalidField(w, r, http.StatusBadRequest, "ruleIds", "Name at least one rule, or leave ruleIds out for every rule.")
			return
		}
		for _, id := range ids {
			rule, err := svc.Store.AlertRules().Get(r.Context(), id)
			if errors.Is(err, store.ErrNotFound) {
				invalidField(w, r, http.StatusUnprocessableEntity, "ruleIds", "No such rule: "+id+".")
				return
			}
			if err != nil {
				h.failure(w, r, "rule", err)
				return
			}
			if !mayChange(sub, rule.AgentID) {
				agentForbidden(w, r)
				return
			}
		}
	} else if !sub.SeesEveryAgent() {
		// Every rule includes rules on agents the caller may not see.
		agentForbidden(w, r)
		return
	}
	run, err := svc.Store.AlertRuns().Queue(r.Context(), ids, svc.now())
	if errors.Is(err, store.ErrConflict) {
		writeError(w, r, http.StatusConflict, codeAlertRunInProgress, "Another alert run is queued or running; try again when it ends.", nil)
		return
	}
	if err != nil {
		h.failure(w, r, "run", err)
		return
	}
	writeJSON(w, http.StatusAccepted, runJSON(run))
}

func (h alertHandlers) getRun(w http.ResponseWriter, r *http.Request) {
	svc, _, ok := h.service(w, r)
	if !ok {
		return
	}
	run, err := svc.Store.AlertRuns().Get(r.Context(), r.PathValue("runId"))
	if err != nil {
		h.failure(w, r, "run", err)
		return
	}
	writeJSON(w, http.StatusOK, runJSON(run))
}

func parametersIn(in []gen.AlertRuleParameterInput) []store.RuleParameter {
	out := make([]store.RuleParameter, 0, len(in))
	for _, p := range in {
		sp := store.RuleParameter{Parameter: string(p.Parameter), Enabled: p.Enabled == nil || *p.Enabled}
		if v, err := p.Limit.Get(); err == nil {
			sp.Limit = &v
		}
		if v, err := p.Threshold.Get(); err == nil {
			sp.Threshold = &v
		}
		out = append(out, sp)
	}
	return out
}

func (h alertHandlers) ruleJSON(ctx context.Context, svc *AlertsService, sub policy.Subject, r store.Rule) (gen.AlertRule, error) {
	out := gen.AlertRule{
		Id: r.ID, Name: r.Name, Description: r.Description, Enabled: r.Enabled,
		AgentId: nullable.NewNullNullable[gen.Id](), DestinationIds: slices.Clone(r.DestinationIDs),
		TriggerType: gen.AlertRuleTriggerType(r.TriggerType), Interval: nullable.NewNullNullable[gen.AlertRuleInterval](),
		ScheduleTimeUtc: nullable.NewNullNullable[string](), WindowMinutes: r.SnapshotWindowMinutes,
		Match: gen.AlertRuleMatch(r.ConditionOperator), Parameters: []gen.AlertRuleParameter{}, State: []gen.AlertRuleState{},
		LastEvaluatedAt: nullTime(r.LastEvaluatedAt), LastTriggeredAt: nullTime(r.LastTriggeredAt),
		CreatedAt: apitime.New(r.CreatedAt), UpdatedAt: apitime.New(r.UpdatedAt),
	}
	if out.DestinationIds == nil {
		out.DestinationIds = []gen.Id{}
	}
	if r.AgentID != "" {
		out.AgentId.Set(r.AgentID)
	}
	if r.Interval != "" {
		out.Interval.Set(gen.AlertRuleInterval(r.Interval))
	}
	if r.ScheduleTimeUTC != "" {
		out.ScheduleTimeUtc.Set(r.ScheduleTimeUTC)
	}
	for _, p := range r.Parameters {
		gp := gen.AlertRuleParameter{Parameter: gen.AlertParameter(p.Parameter), Enabled: p.Enabled,
			Limit: nullable.NewNullNullable[int64](), Threshold: nullable.NewNullNullable[float64]()}
		if p.Limit != nil {
			gp.Limit.Set(*p.Limit)
		}
		if p.Threshold != nil {
			gp.Threshold.Set(*p.Threshold)
		}
		out.Parameters = append(out.Parameters, gp)
	}
	states, err := svc.Store.AlertStates().List(ctx, r.ID)
	if err != nil {
		return out, err
	}
	for _, st := range states {
		if !sub.SeesAgent(st.AgentID) {
			continue
		}
		gs := gen.AlertRuleState{AgentId: st.AgentID, Status: gen.AlertRuleStateStatus(st.Status),
			Reason: nullable.NewNullNullable[gen.AlertRuleStateReason](), Since: zeroNull(st.Since),
			WindowEnd: apitime.New(st.WindowEnd), FiredWindowEnd: zeroNull(st.FiredWindowEnd), SkippedWindows: st.Skipped}
		if st.Reason != "" {
			gs.Reason.Set(gen.AlertRuleStateReason(st.Reason))
		}
		out.State = append(out.State, gs)
	}
	return out, nil
}

func measuresJSON(ms []alerts.Measure) []gen.AlertMeasure {
	out := make([]gen.AlertMeasure, 0, len(ms))
	for _, m := range ms {
		g := gen.AlertMeasure{Parameter: gen.AlertParameter(m.Parameter),
			Value: nullable.NewNullNullable[float64](), Threshold: nullable.NewNullNullable[float64](),
			Met: nullable.NewNullNullable[bool](), Detail: nullable.NewNullNullable[map[string]float64](),
			Unavailable: nullable.NewNullNullable[gen.AlertMeasureUnavailable]()}
		g.Items.SetNull()
		if m.Value != nil {
			g.Value.Set(*m.Value)
		}
		if m.Threshold != nil {
			g.Threshold.Set(*m.Threshold)
		}
		if m.Met != nil {
			g.Met.Set(*m.Met)
		}
		if m.Detail != nil {
			g.Detail.Set(m.Detail)
		}
		if m.Unavailable != "" {
			g.Unavailable.Set(gen.AlertMeasureUnavailable(m.Unavailable))
		}
		if m.Items != nil {
			items := make([]gen.AlertMeasureItem, len(m.Items))
			for i, it := range m.Items {
				items[i] = gen.AlertMeasureItem{Key: it.Key, Count: it.Count}
			}
			g.Items.Set(items)
		}
		out = append(out, g)
	}
	return out
}

func runJSON(run store.AlertRun) gen.AlertRun {
	out := gen.AlertRun{Id: run.ID, Status: gen.AlertRunStatus(run.Status), RuleIds: slices.Clone(run.RuleIDs),
		QueuedAt: apitime.New(run.QueuedAt), StartedAt: nullTime(run.StartedAt), FinishedAt: nullTime(run.FinishedAt),
		Triggered: nullable.NewNullNullable[int64]()}
	if out.RuleIds == nil {
		out.RuleIds = []gen.Id{}
	}
	if run.Triggered != nil {
		out.Triggered.Set(*run.Triggered)
	}
	return out
}

func nullTime(t *time.Time) nullable.Nullable[gen.Timestamp] {
	if t == nil {
		return nullable.NewNullNullable[gen.Timestamp]()
	}
	return nullable.NewNullableWithValue(apitime.New(*t))
}

func zeroNull(t time.Time) nullable.Nullable[gen.Timestamp] {
	if t.IsZero() {
		return nullable.NewNullNullable[gen.Timestamp]()
	}
	return nullable.NewNullableWithValue(apitime.New(t))
}
