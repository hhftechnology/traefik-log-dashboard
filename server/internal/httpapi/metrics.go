package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"regexp"
	"slices"
	"time"

	"github.com/oapi-codegen/nullable"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/analytics"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/apitime"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/geo"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/policy"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// Metrics routes as the generated server registers them.
const (
	overviewRoute       = http.MethodGet + " " + BaseURL + "/overview"
	trafficMetricsRoute = http.MethodGet + " " + BaseURL + "/metrics/traffic"
	clientMetricsRoute  = http.MethodGet + " " + BaseURL + "/metrics/clients"
	geographyCountries  = http.MethodGet + " " + BaseURL + "/geography/countries"
)

// MetricsSource answers summary reads.
type MetricsSource interface {
	// Run reads the summaries of a query.
	Run(ctx context.Context, q analytics.Query) (analytics.Result, error)
	// Agents returns every known agent: the ones a request without agentId
	// means, cut to those the caller may see.
	Agents(ctx context.Context) ([]store.Agent, error)
}

// MetricsProvider returns the metrics source, or nil while the store has
// not opened; the API then answers 503.
type MetricsProvider func() MetricsSource

// defaultInterval is the interval a request without from covers.
const defaultInterval = time.Hour

// maxInterval bounds one request's interval.
const maxInterval = 400 * 24 * time.Hour

// metricsHandlers serves the overview, traffic and client metrics and
// requests by country from stored summaries. Each request authorizes
// every agent it names, or every agent the caller may see, with
// AllowedAgents before anything is read. The embedded interface is nil:
// only the four methods below are routed to it.
type metricsHandlers struct {
	gen.ServerInterface
	src MetricsProvider
	log *slog.Logger
	now func() time.Time
}

func (h metricsHandlers) routes() map[string]http.HandlerFunc {
	wrapper := &gen.ServerInterfaceWrapper{Handler: h, ErrorHandlerFunc: writeRequestError}
	return map[string]http.HandlerFunc{
		overviewRoute:       wrapper.GetOverview,
		trafficMetricsRoute: wrapper.GetTrafficMetrics,
		clientMetricsRoute:  wrapper.GetClientMetrics,
		geographyCountries:  wrapper.GetGeographyCountries,
		// The geography drill-down (T27.5).
		geographyPlacesRoute:    wrapper.GetGeographyPlaces,
		geographyBreakdownRoute: wrapper.GetGeographyBreakdown,
		geographySpreadRoute:    wrapper.GetGeographySpread,
	}
}

// metricsRequest is what the four operations share.
type metricsRequest struct {
	src    MetricsSource
	agents []store.Agent // the selected agents that are registered
	query  analytics.Query
}

var agentIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// prepare checks the parameters, authorizes the agents with AllowedAgents
// for the metrics permission and returns the query. It answers the
// request itself and returns false when it can't go on.
func (h metricsHandlers) prepare(w http.ResponseWriter, r *http.Request, ids *gen.AgentIdsQuery, from, to *gen.Timestamp, bucketMs *int) (metricsRequest, bool) {
	return h.prepareFor(w, r, policy.MetricsRead, ids, from, to, bucketMs)
}

// prepareFor is prepare for the operation's permission perm.
func (h metricsHandlers) prepareFor(w http.ResponseWriter, r *http.Request, perm string, ids *gen.AgentIdsQuery, from, to *gen.Timestamp, bucketMs *int) (metricsRequest, bool) {
	src := h.src()
	if src == nil {
		writeUnavailable(w, r, h.log, errors.New("summaries are not ready"))
		return metricsRequest{}, false
	}
	var requested []string
	if ids != nil {
		if len(*ids) == 0 || len(*ids) > 100 {
			writeError(w, r, http.StatusBadRequest, codeBadRequest, "agentId takes 1 to 100 agent IDs.", map[string]any{"parameter": "agentId"})
			return metricsRequest{}, false
		}
		for _, id := range *ids {
			if !agentIDPattern.MatchString(id) || slices.Contains(requested, id) {
				writeError(w, r, http.StatusBadRequest, codeBadRequest, "agentId must be distinct agent IDs.", map[string]any{"parameter": "agentId"})
				return metricsRequest{}, false
			}
			requested = append(requested, id)
		}
	}
	end := h.clock()
	if to != nil {
		end = to.UTC()
	}
	start := end.Add(-defaultInterval)
	if from != nil {
		start = from.UTC()
	}
	if !start.Before(end) || end.Sub(start) > maxInterval {
		writeError(w, r, http.StatusBadRequest, codeBadRequest, "from must be before to, at most 400 days apart.", map[string]any{"parameter": "from"})
		return metricsRequest{}, false
	}
	var width time.Duration
	if bucketMs != nil {
		width = time.Duration(*bucketMs) * time.Millisecond
		if !slices.Contains(analytics.BucketWidths, width) {
			writeError(w, r, http.StatusBadRequest, codeBadRequest, "bucketMs is not one of the offered widths.", map[string]any{"parameter": "bucketMs"})
			return metricsRequest{}, false
		}
	}

	sub, ok := policy.FromContext(r.Context())
	if !ok {
		writeError(w, r, http.StatusForbidden, codeForbidden, "You don't have permission for this.", nil)
		return metricsRequest{}, false
	}
	known, err := src.Agents(r.Context())
	if err != nil {
		writeUnavailable(w, r, h.log, err)
		return metricsRequest{}, false
	}
	knownIDs := make([]string, len(known))
	for i, a := range known {
		knownIDs[i] = a.ID
	}
	// Combined reads only ever see what the policy allows: a named agent
	// the caller may not see refuses the whole request, and a caller who
	// sees no agent gets 403, never an empty success.
	allowed, err := policy.AllowedAgents(sub, perm, requested, knownIDs)
	if err != nil {
		writeForbidden(w, r, sub, perm)
		return metricsRequest{}, false
	}
	req := metricsRequest{src: src, query: analytics.Query{AgentIDs: allowed, From: start, To: end, Bucket: width}}
	for _, a := range known {
		if slices.Contains(allowed, a.ID) {
			req.agents = append(req.agents, a)
		}
	}
	return req, true
}

func (h metricsHandlers) clock() time.Time {
	if h.now != nil {
		return h.now().UTC()
	}
	return time.Now().UTC()
}

// run reads the summaries and answers errors itself.
func (h metricsHandlers) run(w http.ResponseWriter, r *http.Request, req metricsRequest) (analytics.Result, bool) {
	res, err := req.src.Run(r.Context(), req.query)
	switch {
	case errors.Is(err, analytics.ErrTooManyBuckets):
		writeError(w, r, http.StatusBadRequest, codeBadRequest, "The interval holds too many buckets of this width.", map[string]any{"parameter": "bucketMs"})
		return res, false
	case err != nil:
		writeUnavailable(w, r, h.log, err)
		return res, false
	}
	return res, true
}

// GetOverview serves GET /overview.
func (h metricsHandlers) GetOverview(w http.ResponseWriter, r *http.Request, p gen.GetOverviewParams) {
	req, ok := h.prepare(w, r, p.AgentId, p.From, p.To, nil)
	if !ok {
		return
	}
	res, ok := h.run(w, r, req)
	if !ok {
		return
	}
	var out gen.Overview
	out.Interval = interval(res)
	out.Agents.Total = int64(len(req.query.AgentIDs))
	for _, id := range req.query.AgentIDs {
		switch agentStatus(req.agents, id) {
		case "online":
			out.Agents.Online++
		case "offline", "unauthorized", "error":
			out.Agents.Offline++
		default:
			out.Agents.Unknown++
		}
	}
	out.Requests.Total, out.Requests.Errors4xx, out.Requests.Errors5xx = nullNull[int64](), nullNull[int64](), nullNull[int64]()
	out.Latency.P50Ms, out.Latency.P95Ms, out.Latency.P99Ms, out.Latency.AverageMs =
		nullNull[gen.DurationMs](), nullNull[gen.DurationMs](), nullNull[gen.DurationMs](), nullNull[gen.DurationMs]()
	if t := res.Total; t != nil {
		out.Requests.Total = nullable.NewNullableWithValue(t.Requests)
		out.Requests.Errors4xx = nullable.NewNullableWithValue(t.Errors4xx())
		out.Requests.Errors5xx = nullable.NewNullableWithValue(t.Errors5xx())
		out.Latency.P50Ms = quantile(&t.Latency, 0.50)
		out.Latency.P95Ms = quantile(&t.Latency, 0.95)
		out.Latency.P99Ms = quantile(&t.Latency, 0.99)
		if m, ok := t.Latency.Mean(); ok {
			out.Latency.AverageMs = nullable.NewNullableWithValue(int64(math.Round(m)))
		}
	}
	// Alert runs are stored from the alerts packets on; until then none
	// is counted.
	out.Alerts.Triggered = 0
	writeJSON(w, http.StatusOK, out)
}

// seriesPoint has the fields and tags of gen.TrafficMetrics' series items.
type seriesPoint = struct {
	Complete bool                              `json:"complete"`
	Errors   nullable.Nullable[int64]          `json:"errors"`
	P95Ms    nullable.Nullable[gen.DurationMs] `json:"p95Ms"`
	Requests nullable.Nullable[int64]          `json:"requests"`
	Start    gen.Timestamp                     `json:"start"`
}

// GetTrafficMetrics serves GET /metrics/traffic.
func (h metricsHandlers) GetTrafficMetrics(w http.ResponseWriter, r *http.Request, p gen.GetTrafficMetricsParams) {
	var bucket *int
	if p.BucketMs != nil {
		v := int(*p.BucketMs)
		bucket = &v
	}
	top, ok := topParam(w, r, p.Top)
	if !ok {
		return
	}
	req, ok := h.prepare(w, r, p.AgentId, p.From, p.To, bucket)
	if !ok {
		return
	}
	res, ok := h.run(w, r, req)
	if !ok {
		return
	}
	out := gen.TrafficMetrics{Interval: interval(res), BucketMs: res.Bucket.Milliseconds()}
	out.Series = make([]seriesPoint, len(res.Buckets))
	for i, b := range res.Buckets {
		s := &out.Series[i]
		s.Start, s.Complete = apitime.New(b.Start), b.Complete
		s.Requests, s.Errors, s.P95Ms = nullNull[int64](), nullNull[int64](), nullNull[gen.DurationMs]()
		if b.Summary != nil {
			s.Requests = nullable.NewNullableWithValue(b.Summary.Requests)
			s.Errors = nullable.NewNullableWithValue(b.Summary.Errors4xx() + b.Summary.Errors5xx())
			s.P95Ms = quantile(&b.Summary.Latency, 0.95)
		}
	}
	t := res.Total
	out.Totals.Requests, out.Totals.Errors4xx, out.Totals.Errors5xx = nullNull[int64](), nullNull[int64](), nullNull[int64]()
	out.Totals.SizeBytes = nullNull[gen.SizeBytes]()
	if t != nil {
		out.Totals.Requests = nullable.NewNullableWithValue(t.Requests)
		out.Totals.Errors4xx = nullable.NewNullableWithValue(t.Errors4xx())
		out.Totals.Errors5xx = nullable.NewNullableWithValue(t.Errors5xx())
		if t.ResponseBytesRecords > 0 {
			out.Totals.SizeBytes = nullable.NewNullableWithValue(t.ResponseBytes)
		}
	}
	out.Top.Services = topList(t, dimOf(t, func(s *analytics.Summary) *analytics.TopK { return &s.Services }), top)
	out.Top.Routers = topList(t, dimOf(t, func(s *analytics.Summary) *analytics.TopK { return &s.Routers }), top)
	out.Top.Hosts = topList(t, dimOf(t, func(s *analytics.Summary) *analytics.TopK { return &s.Hosts }), top)
	out.Top.Paths = topList(t, dimOf(t, func(s *analytics.Summary) *analytics.TopK { return &s.Paths }), top)
	out.Top.Statuses = topList(t, dimOf(t, func(s *analytics.Summary) *analytics.TopK { return &s.StatusCodes }), top)
	writeJSON(w, http.StatusOK, out)
}

// GetClientMetrics serves GET /metrics/clients. Summaries hold no client
// addresses (owner decision P4, provisional: they come from a live window
// or the raw archive), so the client address list has no entries, every
// request counts as other, and unique clients are unknown.
func (h metricsHandlers) GetClientMetrics(w http.ResponseWriter, r *http.Request, p gen.GetClientMetricsParams) {
	top, ok := topParam(w, r, p.Top)
	if !ok {
		return
	}
	req, ok := h.prepare(w, r, p.AgentId, p.From, p.To, nil)
	if !ok {
		return
	}
	res, ok := h.run(w, r, req)
	if !ok {
		return
	}
	out := gen.ClientMetrics{Interval: interval(res)}
	t := res.Total
	out.Totals.Requests, out.Totals.UniqueClients = nullNull[int64](), nullNull[int64]()
	if t != nil {
		out.Totals.Requests = nullable.NewNullableWithValue(t.Requests)
	}
	out.Top.ClientIps = topList(t, &analytics.TopK{}, top)
	out.Top.UserAgents = topList(t, dimOf(t, func(s *analytics.Summary) *analytics.TopK { return &s.UserAgents }), top)
	out.Top.Countries = topList(t, dimOf(t, func(s *analytics.Summary) *analytics.TopK { return &s.Countries }), top)
	writeJSON(w, http.StatusOK, out)
}

// countryItem and placeItem have the fields and tags of
// gen.GeographyCountries' items and locations.
type countryItem = struct {
	CountryCode gen.CountryCode `json:"countryCode"`
	Requests    int64           `json:"requests"`
}

type placeItem = struct {
	City        nullable.Nullable[string] `json:"city"`
	CountryCode gen.CountryCode           `json:"countryCode"`
	Latitude    float32                   `json:"latitude"`
	Longitude   float32                   `json:"longitude"`
	Requests    int64                     `json:"requests"`
}

// GetGeographyCountries serves GET /geography/countries from the country
// dimension of the stored summaries, which the server works out at
// ingestion (package geo), so the web app, the mobile app and alerts read
// one set of totals and no client looks addresses up to count them.
// Countries, private and unknown requests and otherRequests add up to the
// total whatever top is (#188); an interval with missing input is not
// complete, and with no input at all its totals are null, never 0.
// Summaries keep countries, not places, so locations is always empty: no
// coordinates are made up.
func (h metricsHandlers) GetGeographyCountries(w http.ResponseWriter, r *http.Request, p gen.GetGeographyCountriesParams) {
	top, ok := topParam(w, r, p.Top)
	if !ok {
		return
	}
	req, ok := h.prepareFor(w, r, policy.GeographyRead, p.AgentId, p.From, p.To, nil)
	if !ok {
		return
	}
	res, ok := h.run(w, r, req)
	if !ok {
		return
	}
	out := gen.GeographyCountries{Interval: interval(res), Items: []countryItem{}, Locations: []placeItem{}}
	out.Totals.Requests, out.Totals.UnknownRequests, out.Totals.PrivateRequests = nullNull[int64](), nullNull[int64](), nullNull[int64]()
	out.OtherRequests = nullNull[int64]()
	if t := res.Total; t != nil {
		c := geo.AggregateCountries(t.Requests, t.Countries.Items, t.Countries.Other, top)
		out.Totals.Requests = nullable.NewNullableWithValue(c.Requests)
		out.Totals.UnknownRequests = nullable.NewNullableWithValue(c.Unknown)
		out.Totals.PrivateRequests = nullable.NewNullableWithValue(c.Private)
		out.OtherRequests = nullable.NewNullableWithValue(c.Other)
		for _, it := range c.Items {
			out.Items = append(out.Items, countryItem{CountryCode: it.Code, Requests: it.Requests})
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func topParam(w http.ResponseWriter, r *http.Request, p *gen.TopQuery) (int, bool) {
	if p == nil {
		return 10, true
	}
	if *p < 1 || *p > 100 {
		writeError(w, r, http.StatusBadRequest, codeBadRequest, "top takes 1 to 100.", map[string]any{"parameter": "top"})
		return 0, false
	}
	return *p, true
}

func interval(res analytics.Result) gen.Interval {
	out := gen.Interval{From: apitime.New(res.From), To: apitime.New(res.To), Complete: res.Complete}
	if res.Level != "" {
		g := gen.IntervalGranularity(res.Level)
		out.Granularity = &g
	}
	return out
}

func agentStatus(agents []store.Agent, id string) string {
	for _, a := range agents {
		if a.ID == id {
			return a.Status
		}
	}
	return ""
}

func nullNull[T any]() nullable.Nullable[T] { return nullable.NewNullNullable[T]() }

func quantile(hist *analytics.Histogram, q float64) nullable.Nullable[gen.DurationMs] {
	v, ok := hist.Quantile(q)
	if !ok {
		return nullNull[gen.DurationMs]()
	}
	return nullable.NewNullableWithValue(int64(math.Round(v)))
}

// dimOf returns one top list of t, or nil when t is nil.
func dimOf(t *analytics.Summary, dim func(*analytics.Summary) *analytics.TopK) *analytics.TopK {
	if t == nil {
		return nil
	}
	return dim(t)
}

// topItem has the fields and tags of gen.TopList's items.
type topItem = struct {
	Key      string `json:"key"`
	Requests int64  `json:"requests"`
}

// topList cuts a merged top list to n entries; otherRequests is every
// request not in them, so entries plus other equal the total (#188). A
// missing interval (t nil) has no entries and a null other.
func topList(t *analytics.Summary, d *analytics.TopK, n int) gen.TopList {
	out := gen.TopList{OtherRequests: nullNull[int64](), Items: []topItem{}}
	if t == nil {
		return out
	}
	other := t.Requests
	for i, e := range d.Sorted() {
		if i == n {
			break
		}
		out.Items = append(out.Items, topItem{Key: e.Key, Requests: e.Requests})
		other -= e.Requests
	}
	out.OtherRequests = nullable.NewNullableWithValue(other)
	return out
}
