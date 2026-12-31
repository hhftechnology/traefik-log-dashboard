package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"strconv"

	"github.com/oapi-codegen/nullable"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/agents"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/apitime"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
)

// Agent health routes as the generated server registers them.
const (
	agentHealthRoute      = http.MethodGet + " " + BaseURL + "/agents/{agentId}/health"
	agentHealthCheckRoute = http.MethodPost + " " + BaseURL + "/agents/{agentId}/health/check"
)

// AgentHealthSource is the background health checker.
type AgentHealthSource interface {
	// Health returns the agent's last result, or agents.ErrUnknownAgent.
	Health(ctx context.Context, id string) (agents.Result, error)
	// CheckNow checks the agent at once; it returns a
	// *agents.RateLimitedError when asked again too soon.
	CheckNow(ctx context.Context, id string) (agents.Result, error)
	// Summary counts agents by their last result, for readiness.
	Summary() agents.Counts
}

// agentHealthHandlers serves the last health result of an agent and the
// check-now operation. authorize has already checked agents:read and that
// the caller may see the agent in the path. The embedded interface is nil:
// only the two methods below are routed to it.
type agentHealthHandlers struct {
	gen.ServerInterface
	src AgentHealthSource
	log *slog.Logger
}

func (h agentHealthHandlers) routes() map[string]http.HandlerFunc {
	wrapper := &gen.ServerInterfaceWrapper{Handler: h, ErrorHandlerFunc: writeRequestError}
	return map[string]http.HandlerFunc{
		agentHealthRoute:      wrapper.GetAgentHealth,
		agentHealthCheckRoute: wrapper.CheckAgentHealth,
	}
}

func (h agentHealthHandlers) GetAgentHealth(w http.ResponseWriter, r *http.Request, agentID gen.AgentIdPath, _ gen.GetAgentHealthParams) {
	res, err := h.src.Health(r.Context(), agentID)
	h.answer(w, r, res, err)
}

func (h agentHealthHandlers) CheckAgentHealth(w http.ResponseWriter, r *http.Request, agentID gen.AgentIdPath, _ gen.CheckAgentHealthParams) {
	res, err := h.src.CheckNow(r.Context(), agentID)
	h.answer(w, r, res, err)
}

func (h agentHealthHandlers) answer(w http.ResponseWriter, r *http.Request, res agents.Result, err error) {
	var limited *agents.RateLimitedError
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, agentHealthBody(res))
	case errors.Is(err, agents.ErrUnknownAgent):
		writeError(w, r, http.StatusNotFound, codeNotFound, "No such agent.", nil)
	case errors.As(err, &limited):
		w.Header().Set("Retry-After", strconv.Itoa(max(1, int(math.Ceil(limited.RetryAfter.Seconds())))))
		writeError(w, r, http.StatusTooManyRequests, codeRateLimited, "This agent was checked moments ago; try again shortly.", nil)
	default:
		h.log.ErrorContext(r.Context(), "agent health is not available", "request_id", RequestIDFrom(r.Context()), "error", err)
		w.Header().Set("Retry-After", strconv.Itoa(retryUnavailableSeconds))
		writeError(w, r, http.StatusServiceUnavailable, codeUnavailable, "The server cannot serve requests now.", nil)
	}
}

// agentHealthBody is the contract's AgentHealth for a result.
func agentHealthBody(res agents.Result) gen.AgentHealth {
	body := gen.AgentHealth{
		AgentId:   res.AgentID,
		Status:    gen.AgentHealthStatus(res.Status),
		CheckedAt: nullable.NewNullNullable[gen.Timestamp](),
		LatencyMs: nullable.NewNullNullable[gen.DurationMs](),
		Version:   nullable.NewNullNullable[string](),
		Error:     nullable.NewNullNullable[gen.ErrorCode](),
		Message:   nullable.NewNullNullable[string](),
	}
	if body.Status == "" {
		body.Status = agents.StatusUnknown
	}
	if !res.CheckedAt.IsZero() {
		body.CheckedAt = nullable.NewNullableWithValue(apitime.New(res.CheckedAt))
	}
	if res.LatencyOK {
		body.LatencyMs = nullable.NewNullableWithValue(res.Latency.Milliseconds())
	}
	if res.Version != "" {
		body.Version = nullable.NewNullableWithValue(res.Version)
	}
	if res.Code != "" {
		body.Error = nullable.NewNullableWithValue(res.Code)
		body.Message = nullable.NewNullableWithValue(cut(res.Message))
	}
	return body
}
