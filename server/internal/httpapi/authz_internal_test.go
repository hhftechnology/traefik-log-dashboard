package httpapi

import (
	"strings"
	"testing"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/policy"
)

// TestStartupFailsOnRouteWithoutPermission: a route missing from the table,
// or served differently than its entry says, stops the process from
// starting, and the error names the route.
func TestStartupFailsOnRouteWithoutPermission(t *testing.T) {
	const missing = "GET /api/v1/agents/{agentId}"
	err := checkRoutes(func(p string) (policy.Route, bool) {
		if p == missing {
			return policy.Route{}, false
		}
		return policy.Lookup(p)
	})
	if err == nil || !strings.Contains(err.Error(), missing) {
		t.Fatalf("missing route: err = %v, want it named", err)
	}
	const flipped = "GET /api/v1/users"
	err = checkRoutes(func(p string) (policy.Route, bool) {
		r, ok := policy.Lookup(p)
		if p == flipped {
			r.Permission = policy.Public
		}
		return r, ok
	})
	if err == nil || !strings.Contains(err.Error(), flipped) {
		t.Fatalf("public entry for a signed-in route: err = %v, want it named", err)
	}
	if err := checkRoutes(policy.Lookup); err != nil {
		t.Fatal(err)
	}
}
