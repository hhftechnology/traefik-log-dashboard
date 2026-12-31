// Package testagent serves a synthetic v4 agent API (the v1 operations the
// CLI reads) over httptest so CLI tests can run without a real agent. It
// records every request it receives.
package testagent

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
)

// Fixtures holds the JSON bodies the agent answers with.
type Fixtures struct {
	Access []byte // GET /api/v1/logs/access (an AccessLogPage)
	Error  []byte // GET /api/v1/logs/error (an ErrorLogPage)
	System []byte // GET /api/v1/system
	Status []byte // GET /api/v1/status
}

// Request is one recorded request.
type Request struct {
	Path          string
	Query         string
	Authorization string
	Token         string // X-Agent-Token
}

// Agent is a running synthetic agent.
type Agent struct {
	*httptest.Server

	fixtures     Fixtures
	unauthorized atomic.Bool

	mu       sync.Mutex
	requests []Request
}

// New starts a synthetic agent. Call Close when done.
func New(f Fixtures) *Agent {
	a := &Agent{fixtures: f}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/logs/access", a.serve(f.Access))
	mux.HandleFunc("GET /api/v1/logs/error", a.serve(f.Error))
	mux.HandleFunc("GET /api/v1/system", a.serve(f.System))
	mux.HandleFunc("GET /api/v1/status", a.serve(f.Status))
	a.Server = httptest.NewServer(mux)
	return a
}

// SetUnauthorized makes every later request answer 401 with the body the
// agent sends for a revoked or wrong token.
func (a *Agent) SetUnauthorized(on bool) { a.unauthorized.Store(on) }

// Requests returns a copy of the recorded requests in arrival order.
func (a *Agent) Requests() []Request {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]Request(nil), a.requests...)
}

// Reset forgets the recorded requests.
func (a *Agent) Reset() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.requests = nil
}

func (a *Agent) serve(body []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		a.requests = append(a.requests, Request{
			Path:          r.URL.Path,
			Query:         r.URL.RawQuery,
			Authorization: r.Header.Get("Authorization"),
			Token:         r.Header.Get("X-Agent-Token"),
		})
		a.mu.Unlock()

		if a.unauthorized.Load() {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":"unauthorized","message":"The token is missing or not valid."}}` + "\n"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}
}
