package httpapi

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/auth"
)

// TestRoutePermissionsMatchContract keeps routePermissions equal to the
// x-permission of every protected operation in api/openapi.yaml.
func TestRoutePermissionsMatchContract(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "api", "openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Paths map[string]map[string]struct {
			Permission string `yaml:"x-permission"`
		} `yaml:"paths"`
	}
	if err := yaml.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{}
	for path, ops := range doc.Paths {
		for method, op := range ops {
			switch method {
			case "get", "post", "put", "patch", "delete":
			default:
				continue
			}
			if op.Permission != "public" {
				want[strings.ToUpper(method)+" "+BaseURL+path] = op.Permission
			}
		}
	}
	for route, perm := range want {
		if got, ok := routePermissions[route]; !ok || got != perm {
			t.Errorf("%s: routePermissions has %q, the contract %q", route, got, perm)
		}
	}
	for route := range routePermissions {
		if _, ok := want[route]; !ok {
			t.Errorf("%s is in routePermissions but not a protected operation of the contract", route)
		}
	}
}

func TestTokenScopeAllowsOnlyKnownRoutes(t *testing.T) {
	tok := auth.Principal{ID: "u", TokenID: "t", Scopes: []string{"users:read"}}
	if !tokenScopeAllows(tok, listUsersRoute) {
		t.Error("users:read does not allow listing users")
	}
	if tokenScopeAllows(tok, createUserRoute) || tokenScopeAllows(tok, "GET /api/v1/unknown") {
		t.Error("a token reached a route its scopes do not hold")
	}
	if !tokenScopeAllows(auth.Principal{ID: "u", SessionID: "s"}, "GET /api/v1/unknown") {
		t.Error("a session caller is checked by token scopes")
	}
}
