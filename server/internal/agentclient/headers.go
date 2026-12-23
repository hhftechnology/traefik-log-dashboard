package agentclient

import (
	"context"
	"net/http"
)

// AgentTokenHeader carries the agent credential. The dashboard never uses
// Authorization towards an agent, so a reverse proxy in front of the agent
// can own that header for its own Basic Auth.
const AgentTokenHeader = "X-Agent-Token"

// RequestIDHeader carries the request ID the call was made for, when the
// caller set one with WithRequestID.
const RequestIDHeader = "X-Request-Id"

// userAgent names the dashboard to the agent.
const userAgent = "traefik-log-dashboard-server"

// AllowedRequestHeaders is every header the dashboard sets on a request to
// an agent. Nothing a browser or a proxy sent to the dashboard is copied:
// no cookie, no Authorization (Basic or Bearer), no Pangolin access token
// (P-Access-Token-Id, P-Access-Token), no X-Forwarded-* header. The Go
// transport adds Accept-Encoding, and Host and the connection headers
// come from the agent's URL.
var AllowedRequestHeaders = []string{"Accept", "Last-Event-ID", "User-Agent", RequestIDHeader, AgentTokenHeader}

type requestIDKey struct{}

// WithRequestID returns ctx carrying the request ID to send to the agent.
// IDs that don't match the contract's pattern are not sent.
func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestIDKey{}, id)
}

// agentHeaders builds the headers of a request to the agent from scratch,
// from the allowlist only.
func agentHeaders(ctx context.Context, accept, resume, token string) http.Header {
	h := http.Header{}
	h.Set("Accept", accept)
	h.Set("User-Agent", userAgent)
	if resume != "" {
		h.Set("Last-Event-ID", resume)
	}
	if id, _ := ctx.Value(requestIDKey{}).(string); validRequestID(id) {
		h.Set(RequestIDHeader, id)
	}
	if token != "" {
		h.Set(AgentTokenHeader, token)
	}
	return h
}

// validRequestID applies the contract's RequestId pattern,
// ^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$.
func validRequestID(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		alnum := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
		if !alnum && (i == 0 || (c != '.' && c != '_' && c != ':' && c != '-')) {
			return false
		}
	}
	return true
}
