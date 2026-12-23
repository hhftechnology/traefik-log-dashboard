package httpapi

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/auth"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/policy"
)

// authorize admits a signed-in caller only when the policy lets it perform
// the operation: it must hold the operation's x-permission, and an agent in
// the path must be one it may see. A denied agent answers 403 whether or
// not it exists, so the answer never says which agents exist. The handler
// finds the subject in the context, with policy.FromContext, to check the
// agents a request names in its query or body.
//
// A route the table does not know is refused: CheckRoutes stops the
// process from starting with one, and this keeps it closed if it ever ran.
func authorize(pattern string, src policy.Source, log *slog.Logger, next http.Handler) http.Handler {
	route, known := policy.Lookup(pattern)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !known || route.Permission == "" {
			log.ErrorContext(r.Context(), "route has no permission", "route", pattern)
			writeError(w, r, http.StatusForbidden, codeForbidden, "This operation is not permitted.", nil)
			return
		}
		p, ok := auth.FromContext(r.Context())
		if !ok {
			writeError(w, r, http.StatusUnauthorized, codeUnauthorized, "Sign in first.", nil)
			return
		}
		sub, err := src.Subject(r.Context(), p)
		if err != nil {
			writeUnavailable(w, r, log, err)
			return
		}
		agentID := ""
		if route.Agents == policy.AgentsPath {
			agentID = r.PathValue("agentId")
		}
		if !policy.Can(sub, route.Permission, agentID) {
			writeForbidden(w, r, sub, route.Permission)
			return
		}
		next.ServeHTTP(w, r.WithContext(policy.NewContext(r.Context(), sub)))
	})
}

// writeForbidden answers 403. It names the permission the caller lacks,
// which the contract publishes anyway, but never an agent.
func writeForbidden(w http.ResponseWriter, r *http.Request, sub policy.Subject, perm string) {
	if sub.Has(perm) {
		writeError(w, r, http.StatusForbidden, codeForbidden, "You don't have access to this agent.", nil)
		return
	}
	writeError(w, r, http.StatusForbidden, codeForbidden, "You don't have permission for this.",
		map[string]any{"permission": perm})
}

// CheckRoutes reports every operation the server registers that the route
// table gives no permission, and every route whose table entry disagrees
// with how the server serves it (public or signed in). The process refuses
// to start while it reports anything.
func CheckRoutes() error { return checkRoutes(policy.Lookup) }

func checkRoutes(lookup func(string) (policy.Route, bool)) error {
	rec := &routeRecorder{ServeMux: http.NewServeMux()}
	gen.HandlerWithOptions(gen.NewStrictHandler(&apiServer{}, nil), gen.StdHTTPServerOptions{
		BaseURL: BaseURL, BaseRouter: rec,
	})
	var problems []string
	for _, pattern := range rec.patterns {
		route, ok := lookup(pattern)
		switch {
		case !ok || route.Permission == "":
			problems = append(problems, pattern+": no x-permission")
		case route.Public() != signedOut(pattern):
			problems = append(problems, fmt.Sprintf("%s: x-permission %s, but the server serves it %s",
				pattern, route.Permission, map[bool]string{true: "without a credential", false: "only signed in"}[signedOut(pattern)]))
		case !route.Public() && !policy.Known(route.Permission):
			problems = append(problems, pattern+": unknown permission "+route.Permission)
		}
	}
	if len(problems) > 0 {
		slices.Sort(problems)
		return errors.New("httpapi: routes without a usable permission: " + strings.Join(problems, "; "))
	}
	return nil
}

// routeRecorder is a router that only notes the patterns registered on it.
type routeRecorder struct {
	*http.ServeMux
	patterns []string
}

func (r *routeRecorder) HandleFunc(pattern string, _ func(http.ResponseWriter, *http.Request)) {
	r.patterns = append(r.patterns, pattern)
}
