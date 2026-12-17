package httpapi

import (
	"context"
	"fmt"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/oapi-codegen/nullable"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/apitime"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
)

// CheckFunc reports whether a dependency is ready. Its error text is shown
// in the readiness report, so it must hold no secrets or host paths.
type CheckFunc func(ctx context.Context) error

type readinessCheck struct {
	name     string
	required bool
	check    CheckFunc
}

// Readiness holds the checks behind GET /health/ready. Packets register
// theirs at start: the store (T08.1), agents (T11.3).
type Readiness struct {
	mu      sync.RWMutex
	checks  []readinessCheck
	timeout time.Duration
}

// maxMessage is the contract's maxLength for HealthCheck.message.
const maxMessage = 512

// NewReadiness returns a registry with no checks, which reports ready.
func NewReadiness() *Readiness {
	return &Readiness{timeout: 2 * time.Second}
}

// Register adds a check. A failing required check makes the server not
// ready; a failing optional one is only reported.
func (r *Readiness) Register(name string, required bool, check CheckFunc) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.checks = append(r.checks, readinessCheck{name: name, required: required, check: check})
}

// Report runs every check at once, each bounded by the check timeout, and
// returns the report in registration order and whether the server is ready.
func (r *Readiness) Report(ctx context.Context) (gen.HealthReady, bool) {
	r.mu.RLock()
	checks := append([]readinessCheck(nil), r.checks...)
	timeout := r.timeout
	r.mu.RUnlock()

	results := make([]gen.HealthCheck, len(checks))
	var wg sync.WaitGroup
	for i, c := range checks {
		wg.Go(func() { results[i] = runCheck(ctx, c, timeout) })
	}
	wg.Wait()

	ready := true
	for i, c := range checks {
		if c.required && results[i].Status != "ok" {
			ready = false
		}
	}
	report := gen.HealthReady{
		Status:    "ok",
		CheckedAt: apitime.New(time.Now()),
		Checks:    results,
	}
	if !ready {
		report.Status = "not_ready"
	}
	// Agent counts arrive with the agent checker (T11.3); until then no
	// agent is configured and no check has run.
	report.Agents.Reachable = nullable.NewNullNullable[int64]()
	report.Agents.Unreachable = nullable.NewNullNullable[int64]()
	return report, ready
}

func runCheck(ctx context.Context, c readinessCheck, timeout time.Duration) (res gen.HealthCheck) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	start := time.Now()
	res = gen.HealthCheck{Name: c.name, Required: c.required, Status: "ok", Message: nullable.NewNullNullable[string]()}
	defer func() {
		if v := recover(); v != nil {
			res.Status = "failing"
			res.Message = nullable.NewNullableWithValue(cut(fmt.Sprint("check panicked: ", v)))
		}
		res.DurationMs = nullable.NewNullableWithValue(time.Since(start).Milliseconds())
	}()
	if err := c.check(ctx); err != nil {
		res.Status = "failing"
		res.Message = nullable.NewNullableWithValue(cut(err.Error()))
	}
	return res
}

// cut shortens s to at most maxMessage characters on a rune boundary.
func cut(s string) string {
	if utf8.RuneCountInString(s) <= maxMessage {
		return s
	}
	runes := []rune(s)
	return string(runes[:maxMessage-1]) + "…"
}

// GetHealthLive answers 200 while the process serves, whatever its checks
// say, so a probe never restarts the server for a failing dependency.
func (s *apiServer) GetHealthLive(ctx context.Context, _ gen.GetHealthLiveRequestObject) (gen.GetHealthLiveResponseObject, error) {
	return gen.GetHealthLive200JSONResponse{
		Body:    gen.HealthLive{Status: "ok"},
		Headers: gen.GetHealthLive200ResponseHeaders{XRequestId: RequestIDFrom(ctx)},
	}, nil
}

// GetHealthReady answers 200 when every required check passes and 503 with
// the same report when one fails.
func (s *apiServer) GetHealthReady(ctx context.Context, _ gen.GetHealthReadyRequestObject) (gen.GetHealthReadyResponseObject, error) {
	report, ready := s.readiness.Report(ctx)
	if !ready {
		return gen.GetHealthReady503JSONResponse{NotReadyJSONResponse: gen.NotReadyJSONResponse{
			Body:    report,
			Headers: gen.NotReadyResponseHeaders{XRequestId: RequestIDFrom(ctx)},
		}}, nil
	}
	return gen.GetHealthReady200JSONResponse{
		Body:    report,
		Headers: gen.GetHealthReady200ResponseHeaders{XRequestId: RequestIDFrom(ctx)},
	}, nil
}
