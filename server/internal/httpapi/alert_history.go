package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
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
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/policy"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// Alert history routes as the generated server registers them (T13.4).
const (
	listAlertHistoryRoute  = http.MethodGet + " " + BaseURL + "/alerts/history"
	alertHistoryStatsRoute = http.MethodGet + " " + BaseURL + "/alerts/history/stats"
)

// defaultHistoryRetention is the alert history retention used when the
// service has no retention source: 90 days, as analytics.DefaultRetention.
const defaultHistoryRetention = 90 * 24 * time.Hour

// historyHandlers serves alert history and its statistics from the events
// and the delivery outbox. Viewers, operators and administrators read
// them, mobile clients and API tokens included, limited to the agents the
// caller may see. The embedded interface is nil: only the two methods
// below are routed to it.
type historyHandlers struct {
	gen.ServerInterface
	svc AlertsProvider
	log *slog.Logger
}

func (h historyHandlers) routes() map[string]http.HandlerFunc {
	wrapper := &gen.ServerInterfaceWrapper{Handler: h, ErrorHandlerFunc: writeRequestError}
	return map[string]http.HandlerFunc{
		listAlertHistoryRoute:  wrapper.ListAlertHistory,
		alertHistoryStatsRoute: wrapper.GetAlertHistoryStats,
	}
}

// historyScope is what both operations read: the agents and the interval.
type historyScope struct {
	svc *AlertsService
	// agents is nil when the caller sees every agent and named none, so
	// the history of deleted agents is included.
	agents    []string
	requested []string
	from, to  time.Time
}

func (s *AlertsService) historyRetention(ctx context.Context) (time.Duration, error) {
	if s.HistoryRetention == nil {
		return defaultHistoryRetention, nil
	}
	return s.HistoryRetention(ctx)
}

// scope checks the agents and the interval. It answers the request itself
// and returns false when it can't go on.
func (h historyHandlers) scope(w http.ResponseWriter, r *http.Request, ids *gen.AgentIdsQuery, from, to *gen.Timestamp) (historyScope, bool) {
	svc := h.svc()
	if svc == nil {
		writeUnavailable(w, r, h.log, errors.New("alerts are not ready"))
		return historyScope{}, false
	}
	sub, ok := policy.FromContext(r.Context())
	if !ok {
		writeError(w, r, http.StatusUnauthorized, codeUnauthorized, "Sign in first.", nil)
		return historyScope{}, false
	}
	sc := historyScope{svc: svc}
	if ids != nil {
		if len(*ids) == 0 || len(*ids) > 100 {
			writeError(w, r, http.StatusBadRequest, codeBadRequest, "agentId takes 1 to 100 agent IDs.", map[string]any{"parameter": "agentId"})
			return sc, false
		}
		for _, id := range *ids {
			if !agentIDPattern.MatchString(id) || slices.Contains(sc.requested, id) {
				writeError(w, r, http.StatusBadRequest, codeBadRequest, "agentId must be distinct agent IDs.", map[string]any{"parameter": "agentId"})
				return sc, false
			}
			sc.requested = append(sc.requested, id)
		}
	}
	if len(sc.requested) > 0 || !sub.SeesEveryAgent() {
		known, err := svc.Store.Agents().List(r.Context())
		if err != nil {
			writeUnavailable(w, r, h.log, err)
			return sc, false
		}
		ids := make([]string, len(known))
		for i, a := range known {
			ids[i] = a.ID
		}
		// A named agent the caller may not see refuses the whole request,
		// and a caller who sees no agent gets 403, never an empty page.
		if sc.agents, err = policy.AllowedAgents(sub, policy.AlertsRead, sc.requested, ids); err != nil {
			writeForbidden(w, r, sub, policy.AlertsRead)
			return sc, false
		}
	}
	sc.to = svc.now()
	if to != nil {
		sc.to = to.UTC()
	}
	if from != nil {
		sc.from = from.UTC()
	} else {
		keep, err := svc.historyRetention(r.Context())
		if err != nil {
			writeUnavailable(w, r, h.log, err)
			return sc, false
		}
		sc.from = sc.to.Add(-keep)
	}
	if !sc.from.Before(sc.to) {
		writeError(w, r, http.StatusBadRequest, codeBadRequest, "from must be before to.", map[string]any{"parameter": "from"})
		return sc, false
	}
	return sc, true
}

const historyCursorPrefix = "h1."

// historyCursor is what a history cursor holds: the last entry's position
// and a digest of the filters it was issued for.
type historyCursor struct {
	At     int64  `json:"t"` // Unix microseconds
	ID     string `json:"i"`
	Filter string `json:"f"`
}

// historyFilter digests the filters a page was read with, so a cursor is
// refused for other filters.
func historyFilter(requested []string, p gen.ListAlertHistoryParams, sc historyScope) string {
	ids := slices.Clone(requested)
	slices.Sort(ids)
	parts := []string{strings.Join(ids, ","), "", ""}
	if p.From != nil {
		parts[1] = strconv.FormatInt(sc.from.UnixMicro(), 10)
	}
	if p.To != nil {
		parts[2] = strconv.FormatInt(sc.to.UnixMicro(), 10)
	}
	for _, v := range []*string{(*string)(p.RuleId), (*string)(p.DestinationType), (*string)(p.Status)} {
		if v != nil {
			parts = append(parts, *v)
		} else {
			parts = append(parts, "")
		}
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:6])
}

// ListAlertHistory serves GET /alerts/history.
func (h historyHandlers) ListAlertHistory(w http.ResponseWriter, r *http.Request, p gen.ListAlertHistoryParams) {
	limit := store.HistoryDefaultLimit
	if p.Limit != nil {
		if *p.Limit < 1 || *p.Limit > store.HistoryMaxLimit {
			invalidField(w, r, http.StatusBadRequest, "limit", "limit must be 1 to 500.")
			return
		}
		limit = *p.Limit
	}
	if p.DestinationType != nil && !slices.Contains([]string{"webhook", "discord", "slack", "telegram"}, string(*p.DestinationType)) {
		invalidField(w, r, http.StatusBadRequest, "destinationType", "destinationType must be webhook, discord, slack or telegram.")
		return
	}
	if p.Status != nil && !slices.Contains(store.HistoryStatuses, string(*p.Status)) {
		invalidField(w, r, http.StatusBadRequest, "status", "status must be pending, delivered, failed, uncertain or skipped.")
		return
	}
	if p.RuleId != nil && !agentIDPattern.MatchString(*p.RuleId) {
		invalidField(w, r, http.StatusBadRequest, "ruleId", "ruleId is not an ID.")
		return
	}
	// One request reads the scope only once the parameters are sound.
	sc, ok := h.scope(w, r, p.AgentId, p.From, p.To)
	if !ok {
		return
	}
	// The scope's interval as the caller set it; without from, the list
	// reaches back to the oldest history kept, which the prune bounds.
	q := store.AlertHistoryQuery{AgentIDs: sc.agents, To: sc.to, Limit: limit}
	if p.From != nil {
		q.From = sc.from
	}
	if p.RuleId != nil {
		q.RuleID = *p.RuleId
	}
	if p.DestinationType != nil {
		q.DestinationType = string(*p.DestinationType)
	}
	if p.Status != nil {
		q.Status = string(*p.Status)
	}
	filter := historyFilter(sc.requested, p, sc)
	if p.Cursor != nil {
		var c historyCursor
		rest, ok := strings.CutPrefix(*p.Cursor, historyCursorPrefix)
		b, err := base64.RawURLEncoding.DecodeString(rest)
		if !ok || err != nil || json.Unmarshal(b, &c) != nil || c.ID == "" || c.Filter != filter {
			writeError(w, r, http.StatusBadRequest, codeCursorInvalid, "The cursor is not one this list issued for these filters.", nil)
			return
		}
		q.After = &store.HistoryCursor{CreatedAt: time.UnixMicro(c.At).UTC(), ID: c.ID}
	}
	// One more than the page shows tells whether another page follows.
	q.Limit = limit + 1
	entries, err := sc.svc.Store.AlertHistory().List(r.Context(), q)
	if err != nil {
		h.failure(w, r, err)
		return
	}
	more := len(entries) > limit
	if more {
		entries = entries[:limit]
	}
	page := gen.AlertHistoryPage{Items: make([]gen.AlertHistoryEntry, 0, len(entries)), NextCursor: nullNull[gen.NextCursor]()}
	for _, e := range entries {
		page.Items = append(page.Items, historyEntryJSON(e))
	}
	if more && len(entries) > 0 {
		last := entries[len(entries)-1].Event
		b, _ := json.Marshal(historyCursor{At: last.CreatedAt.UnixMicro(), ID: last.ID, Filter: filter})
		page.NextCursor = nullable.NewNullableWithValue(historyCursorPrefix + base64.RawURLEncoding.EncodeToString(b))
	}
	writeJSON(w, http.StatusOK, page)
}

// GetAlertHistoryStats serves GET /alerts/history/stats.
func (h historyHandlers) GetAlertHistoryStats(w http.ResponseWriter, r *http.Request, p gen.GetAlertHistoryStatsParams) {
	sc, ok := h.scope(w, r, p.AgentId, p.From, p.To)
	if !ok {
		return
	}
	st, err := sc.svc.Store.AlertHistory().Stats(r.Context(), store.AlertHistoryStatsQuery{
		AgentIDs: sc.agents, From: sc.from, To: sc.to, Since: sc.to.Add(-24 * time.Hour)})
	if err != nil {
		h.failure(w, r, err)
		return
	}
	out := gen.AlertHistoryStats{
		Interval: gen.Interval{From: apitime.New(sc.from), To: apitime.New(sc.to), Complete: true},
		Total:    st.Total, Delivered: st.Delivered, Failed: st.Failed, Pending: st.Pending,
		Uncertain: st.Uncertain, Skipped: st.Skipped, Last24h: st.Last24h,
	}
	d := st.Deliveries
	out.Deliveries.Total, out.Deliveries.Delivered, out.Deliveries.Failed = d.Total, d.Delivered, d.Failed
	out.Deliveries.Uncertain, out.Deliveries.Pending, out.Deliveries.Cancelled = d.Uncertain, d.Pending, d.Cancelled
	writeJSON(w, http.StatusOK, out)
}

func (h historyHandlers) failure(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, store.ErrInvalid):
		writeError(w, r, http.StatusBadRequest, codeBadRequest, "The query is not valid.", nil)
	case errors.Is(err, store.ErrUnavailable), errors.Is(err, context.DeadlineExceeded):
		writeUnavailable(w, r, h.log, err)
	default:
		h.log.ErrorContext(r.Context(), "alerts: history", "error", err)
		writeError(w, r, http.StatusInternalServerError, codeInternal, "Something went wrong.", nil)
	}
}

// historyEntryJSON is an entry as the contract shows it: no URL, token,
// payload or notification text.
func historyEntryJSON(e store.AlertHistoryEntry) gen.AlertHistoryEntry {
	ev := e.Event
	out := gen.AlertHistoryEntry{
		Id:             ev.ID,
		RuleId:         nullNull[gen.Id](),
		RuleName:       ev.RuleName,
		AgentId:        nullable.NewNullableWithValue(ev.AgentID),
		TriggeredAt:    apitime.New(ev.CreatedAt),
		Message:        alerts.Message(ev),
		DeliveryStatus: gen.AlertHistoryEntryDeliveryStatus(e.Status),
		TriggerType:    gen.AlertHistoryEntryTriggerType(ev.Kind),
		WindowStart:    apitime.New(ev.WindowStart),
		WindowEnd:      apitime.New(ev.WindowEnd),
		Complete:       ev.Complete,
		Deliveries:     make([]gen.AlertHistoryDelivery, 0, len(e.Deliveries)),
	}
	if ev.RuleID != "" {
		out.RuleId = nullable.NewNullableWithValue(ev.RuleID)
	}
	for _, d := range e.Deliveries {
		item := gen.AlertHistoryDelivery{
			Id:              d.ItemID,
			DestinationId:   d.DestinationID,
			DestinationName: nullNull[string](),
			DestinationType: nullNull[gen.AlertHistoryDeliveryDestinationType](),
			Target:          nullNull[string](),
			Status:          gen.AlertHistoryDeliveryStatus(alerts.DeliveryStatus(d)),
			Attempts:        int64(d.Attempts),
			LastErrorClass:  nullNull[string](),
			UpdatedAt:       apitime.New(d.UpdatedAt),
		}
		if d.DestinationFound {
			item.DestinationName = nullable.NewNullableWithValue(d.DestinationName)
			item.DestinationType = nullable.NewNullableWithValue(gen.AlertHistoryDeliveryDestinationType(d.DestinationType))
			if d.Target != "" {
				item.Target = nullable.NewNullableWithValue(d.Target)
			}
		}
		if c := alerts.ErrorClass(d); c != "" {
			item.LastErrorClass = nullable.NewNullableWithValue(c)
		}
		out.Deliveries = append(out.Deliveries, item)
	}
	return out
}
