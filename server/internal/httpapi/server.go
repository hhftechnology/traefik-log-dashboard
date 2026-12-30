// Package httpapi serves the v1 API of the dashboard on the standard
// library's ServeMux, through the bindings generated from api/openapi.yaml
// (package gen).
//
// Every operation of the contract is routed. The ones a packet has built
// are listed in implemented, or served directly (the log stream); every
// other one answers 501 with the contract's Error body until its packet
// lands. Unknown paths under /api/
// answer a typed 404, or 405 with an Allow header when the path exists for
// another method.
//
// Paths outside /api/ go to the web app (package web), mounted under the
// configured base path. When the base path is a subpath such as /logs, the
// API also answers under /logs/api/, so a reverse proxy can pass the prefix
// through or strip it. Unknown paths under either prefix get the typed 404,
// never the app shell.
package httpapi

import (
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/auth"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/config"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/policy"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/proxyheaders"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/releases"
)

// BaseURL is the prefix of every v1 operation, the contract's server URL.
const BaseURL = "/api/v1"

// implemented lists the operations served by apiServer, as the generated
// server registers them. A packet that implements an operation adds it here
// and its method to apiServer.
var implemented = map[string]bool{
	http.MethodGet + " " + BaseURL + "/health/live":     true,
	http.MethodGet + " " + BaseURL + "/health/ready":    true,
	http.MethodGet + " " + BaseURL + "/settings/client": true,
	http.MethodGet + " " + BaseURL + "/version":         true,
}

// noStore lists operations whose answers change with the server's
// configuration or its upgrade, so no cache may keep them.
var noStore = map[string]bool{
	http.MethodGet + " " + BaseURL + "/settings/client": true,
	http.MethodGet + " " + BaseURL + "/version":         true,
}

// apiServer implements the operations in implemented. The embedded
// interface is nil: the routes of the other operations answer 501 before
// they reach it, so its methods are never called.
type apiServer struct {
	gen.StrictServerInterface
	readiness *Readiness
	ui        config.UISettings
}

// StreamHandler serves the log stream. The strict bindings can only copy a
// body reader, so the stream gets the generated parameter parsing and writes
// its events itself.
type StreamHandler interface {
	StreamAgentLogs(w http.ResponseWriter, r *http.Request, agentID gen.AgentIdPath, params gen.StreamAgentLogsParams)
}

// streamRoute is the log stream as the generated server registers it.
const streamRoute = http.MethodGet + " " + BaseURL + "/agents/{agentId}/logs/stream"

// streamServer exposes a StreamHandler as the one operation of a generated
// ServerInterfaceWrapper. The embedded interface is nil: only
// StreamAgentLogs is ever routed to it.
type streamServer struct {
	gen.ServerInterface
	h StreamHandler
}

func (s streamServer) StreamAgentLogs(w http.ResponseWriter, r *http.Request, agentID gen.AgentIdPath, params gen.StreamAgentLogsParams) {
	s.h.StreamAgentLogs(w, r, agentID, params)
}

// Options are what NewHandler needs.
type Options struct {
	Logger       *slog.Logger
	MaxBodyBytes int64
	Readiness    *Readiness
	// UI are the web app settings served by GET /api/v1/settings/client.
	// UI.BasePath is also where Web and the prefixed API are mounted.
	UI config.UISettings
	// Web serves every path outside /api/; nil answers them with 404.
	Web http.Handler
	// Stream serves the log stream; nil leaves it at 501.
	Stream StreamHandler
	// Setup enrolls the first administrator and keeps every other
	// operation, except probes, the version and client settings, at 403
	// setup_required until it has. The process always sets it; nil, for
	// tests of other behavior only, leaves the API ungated and /setup at 501.
	Setup SetupService
	// Auth says who sends each request. Every operation except probes,
	// the version, client settings, setup and sign-in answers 401 without
	// a credential it accepts. The process always sets it; nil, for tests
	// of other behavior only, leaves operations unauthenticated.
	Auth auth.Authenticator
	// Accounts serves sign-in, sessions, the caller's password and user
	// administration; nil leaves those operations at 501.
	Accounts AccountsProvider
	// Policy turns a signed-in caller into what it may do. Every
	// operation that needs a credential also needs its x-permission, and
	// an agent in its path the caller may see. Nil means policy.RoleOnly:
	// the role alone, with no stored agents or grants.
	Policy policy.Source
	// Changes is told when a user's role, access, account or sessions
	// change, so open streams re-check at once. Nil tells nobody; streams
	// then notice at their next periodic check.
	Changes *policy.Changes
	// Metrics serves the overview and the traffic and client metrics from
	// stored summaries; nil leaves those operations at 501.
	Metrics MetricsProvider
	// Retention serves the summary retention settings; nil leaves them at
	// 501.
	Retention RetentionProvider
	// Agents serves agent registrations, import, export and each user's
	// agent selection; nil leaves those operations at 501.
	Agents AgentsProvider
	// Archive serves archive search, export and settings; nil leaves them
	// at 501.
	Archive ArchiveProvider
	// Audit records archive settings changes, purges and exports and
	// agent changes, imports and exports; nil writes them to AuditLog, or
	// to Logger without one.
	Audit AuditFunc
	// AgentHealth serves each agent's last health check and the check-now
	// operation; nil leaves them at 501.
	AgentHealth AgentHealthSource
	// Alerts serves alert rules, rule tests, manual runs and
	// notification destinations; nil leaves them at 501.
	Alerts AlertsProvider
	// Geography serves the GeoIP status and address lookups; nil leaves
	// them at 501.
	Geography GeographySource
	// AgentOps serves the operations forwarded to an agent: its system
	// report, access and error log pages and log files; nil leaves them at
	// 501.
	AgentOps AgentOpsSource
	// TrustedProxies are the peers whose X-Forwarded-For names the client
	// for rate limits and session records; the zero value trusts none.
	TrustedProxies proxyheaders.Trusted
	// AuditLog serves the audit log; nil leaves it at 501.
	AuditLog AuditProvider
	// Releases serves the update check status and refresh; nil leaves
	// them at 501.
	Releases ReleasesSource
	// AgentVersions lists the versions each agent reports, for the
	// versions report; nil leaves it at 501.
	AgentVersions releases.AgentSource
	// Settings serves the runtime settings and the migration notice
	// (GET and PATCH /settings), and the stored client settings on GET
	// /settings/client; nil leaves /settings at 501 and the client
	// settings at the configured values.
	Settings SettingsProvider
}

// routeMux sends the generated routes of implemented operations to the
// generated handlers, routes in direct to their own handlers, and every
// other route to the 501 answer. With a setup service, every route not in
// openBeforeSetup is gated until the first administrator exists; with an
// authenticator, every route but those and sign-in needs a credential.
type routeMux struct {
	*http.ServeMux
	direct map[string]http.HandlerFunc
	setup  SetupService
	authn  auth.Authenticator
	policy policy.Source
	log    *slog.Logger
}

func (m routeMux) HandleFunc(pattern string, h func(http.ResponseWriter, *http.Request)) {
	var handler http.Handler
	switch d, ok := m.direct[pattern]; {
	case ok:
		handler = d
	case implemented[pattern] && noStore[pattern]:
		handler = withNoStore(http.HandlerFunc(h))
	case implemented[pattern]:
		handler = http.HandlerFunc(h)
	default:
		handler = notImplemented(pattern)
	}
	if m.authn != nil && !signedOut(pattern) {
		handler = requireAuth(m.authn, m.log, authorize(pattern, m.policy, m.log, handler))
	}
	if m.setup != nil && !openBeforeSetup[pattern] {
		handler = gate(m.setup, m.log, handler)
	}
	m.Handle(pattern, handler)
}

// NewHandler returns the API with its middleware.
func NewHandler(o Options) http.Handler {
	if o.Readiness == nil {
		o.Readiness = NewReadiness()
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if o.Policy == nil {
		o.Policy = policy.RoleOnly{}
	}
	mux := http.NewServeMux()
	strict := gen.NewStrictHandlerWithOptions(&apiServer{readiness: o.Readiness, ui: o.UI}, nil, gen.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  writeRequestError,
		ResponseErrorHandlerFunc: responseErrorHandler(o.Logger),
	})
	direct := map[string]http.HandlerFunc{}
	if o.Stream != nil {
		wrapper := &gen.ServerInterfaceWrapper{Handler: streamServer{h: o.Stream}, ErrorHandlerFunc: writeRequestError}
		direct[streamRoute] = wrapper.StreamAgentLogs
	}
	if o.Setup != nil {
		sh := setupHandlers{svc: o.Setup, log: o.Logger}
		direct[setupStatusRoute] = sh.status
		direct[setupCompleteRoute] = sh.complete
	}
	if o.Accounts != nil {
		for route, h := range (accountHandlers{svc: o.Accounts, log: o.Logger, changes: o.Changes}).routes() {
			direct[route] = h
		}
		for route, h := range (oidcHandlers{svc: o.Accounts, log: o.Logger, changes: o.Changes}).routes() {
			direct[route] = h
		}
	}
	if o.Metrics != nil {
		for route, h := range (metricsHandlers{src: o.Metrics, log: o.Logger}).routes() {
			direct[route] = h
		}
	}
	if o.Retention != nil {
		for route, h := range (retentionHandlers{svc: o.Retention, log: o.Logger}).routes() {
			direct[route] = h
		}
	}
	if o.Agents != nil {
		audit := o.Audit
		if audit == nil {
			audit = storeAudit(o.AuditLog, o.Logger)
		}
		for route, h := range (agentHandlers{svc: o.Agents, log: o.Logger, audit: audit}).routes() {
			direct[route] = h
		}
	}
	if o.Archive != nil {
		audit := o.Audit
		if audit == nil {
			audit = storeAudit(o.AuditLog, o.Logger)
		}
		for route, h := range (archiveHandlers{svc: o.Archive, log: o.Logger, audit: audit}).routes() {
			direct[route] = h
		}
	}
	if o.AgentHealth != nil {
		for route, h := range (agentHealthHandlers{src: o.AgentHealth, log: o.Logger}).routes() {
			direct[route] = h
		}
	}
	if o.Alerts != nil {
		for route, h := range (alertHandlers{svc: o.Alerts, log: o.Logger}).routes() {
			direct[route] = h
		}
		for route, h := range (destinationHandlers{svc: o.Alerts, log: o.Logger}).routes() {
			direct[route] = h
		}
		for route, h := range (historyHandlers{svc: o.Alerts, log: o.Logger}).routes() {
			direct[route] = h
		}
	}
	if o.Geography != nil {
		for route, h := range (geographyHandlers{src: o.Geography, log: o.Logger}).routes() {
			direct[route] = h
		}
	}
	if o.AgentOps != nil {
		for route, h := range (agentOpsHandlers{src: o.AgentOps, log: o.Logger, key: newOpsCursorKey()}).routes() {
			direct[route] = h
		}
	}
	if o.AuditLog != nil {
		for route, h := range (auditHandlers{src: o.AuditLog, log: o.Logger}).routes() {
			direct[route] = h
		}
	}
	for route, h := range (releaseHandlers{src: o.Releases, versions: o.AgentVersions, log: o.Logger}).routes() {
		direct[route] = h
	}
	if o.Settings != nil {
		for route, h := range (settingsHandlers{svc: o.Settings, ui: o.UI, log: o.Logger}).routes() {
			direct[route] = h
		}
	}
	gen.HandlerWithOptions(strict, gen.StdHTTPServerOptions{
		BaseURL:          BaseURL,
		BaseRouter:       routeMux{ServeMux: mux, direct: direct, setup: o.Setup, authn: o.Auth, policy: o.Policy, log: o.Logger},
		ErrorHandlerFunc: writeRequestError,
	})
	mux.Handle(apiPrefix, unknownAPI(mux))
	api := http.Handler(mux)
	if base := o.UI.BasePath; base != "" {
		// The prefixed API answers exactly as the root one does.
		mux.Handle(base+apiPrefix, http.StripPrefix(base, api))
	}
	web := o.Web
	if web == nil {
		web = http.NotFoundHandler()
	}
	mux.Handle("/", web)
	// Cross-origin writes are refused before any handler runs, so the
	// session cookie can't be used by another site.
	return proxyheaders.Resolve(o.TrustedProxies, chain(crossOrigin(mux), o.Logger, o.MaxBodyBytes))
}

// withNoStore marks a response as not to be cached.
func withNoStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

// apiPrefix catches every API path no operation matched. Paths outside it
// are the web app's.
const apiPrefix = "/api/"

// probeMethods are the methods an Allow header can name.
var probeMethods = []string{
	http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete,
}

// unknownAPI answers 405 when the path is an operation's under another
// method, and 404 otherwise.
func unknownAPI(mux *http.ServeMux) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var allow []string
		for _, m := range probeMethods {
			probe := r.Clone(r.Context())
			probe.Method = m
			if _, pattern := mux.Handler(probe); pattern != "" && pattern != apiPrefix {
				allow = append(allow, m)
			}
		}
		if len(allow) > 0 {
			w.Header().Set("Allow", strings.Join(allow, ", "))
			writeError(w, r, http.StatusMethodNotAllowed, codeMethodNotAllowed,
				"This path does not accept the "+r.Method+" method.", nil)
			return
		}
		writeError(w, r, http.StatusNotFound, codeNotFound, "No API operation has this path.", nil)
	}
}

// Server limits. Streams lift the write deadline per response with
// LiftWriteDeadline; everything else must finish within WriteTimeout.
const (
	readHeaderTimeout = 10 * time.Second
	readTimeout       = 30 * time.Second
	writeTimeout      = 60 * time.Second
	idleTimeout       = 120 * time.Second
	maxHeaderBytes    = 64 << 10
)

// NewServer returns an http.Server for h with the server's timeouts and
// header limit. errLog receives the server's own errors, such as TLS
// handshake failures; nil keeps the standard logger.
func NewServer(addr string, h http.Handler, errLog *slog.Logger) *http.Server {
	s := &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       idleTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
	}
	if errLog != nil {
		s.ErrorLog = slog.NewLogLogger(errLog.Handler(), slog.LevelWarn)
	}
	return s
}
