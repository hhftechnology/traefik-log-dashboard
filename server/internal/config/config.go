// Package config loads the dashboard server's settings from the environment.
//
// Load is a pure function over an environment lookup, so tests pass a map.
// It checks every value, reports every problem at once with the variable's
// name, and returns an immutable Config: its fields are unexported and its
// getters return copies.
//
// v4 names start with DASHBOARD_. The names v3 read are still accepted as
// fallbacks; when both are set, the v4 name wins. server/README.md maps every
// v3 setting to its v4 name, its new home or the reason it was retired.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/geo"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/proxyheaders"
)

// UISettings are the values the web app reads at start. T07.3 serves them;
// they mirror v3's runtime-config.js where a setting survived.
type UISettings struct {
	BasePath                     string
	BaseDomain                   string
	ShowDemoPage                 bool
	SkipIntroPage                bool
	RefreshIntervalMs            int64
	MaxLogsDisplay               int64
	MaxHistoryLoad               int64
	TrafficTopItemsLimit         int64
	ParserTrendWindowMinutes     int64
	AgentsEnvOnly                bool
	HideInternalTrafficDefault   bool
	InternalNoisePathPrefixes    []string
	InternalNoiseServicePatterns []string
	// Geography reports that requests are placed by country: GeoIP lookups
	// are on and a local location database file is set, the only source the
	// summaries read at ingestion. Whether the file loaded is the GeoIP
	// status's to say (GET /geography/status).
	Geography bool
	// Map is the basemap the geography map draws on (T18.3).
	Map MapSettings
	// CountryOutlines is DASHBOARD_COUNTRY_OUTLINES: country tables and
	// client addresses draw a small country outline before the text (T18.4
	// prototype, off by default).
	CountryOutlines bool
	// GeoBreakdown reports that places are counted by service and router:
	// Geography with DASHBOARD_GEO_BREAKDOWN on. GeoCities adds regions
	// and cities (DASHBOARD_GEO_CITIES).
	GeoBreakdown bool
	GeoCities    bool
}

// MapSettings name the basemap the web app's geography map loads in the
// visitor's browser: a MapLibre style document per theme and a plain-text
// credit. The default is OpenFreeMap's public instance, which needs no key.
type MapSettings struct {
	// Enabled is DASHBOARD_MAP_ENABLED. False draws no basemap, so the
	// browser contacts no tile provider.
	Enabled bool
	// LightStyleURL and DarkStyleURL are DASHBOARD_MAP_STYLE_LIGHT and
	// DASHBOARD_MAP_STYLE_DARK: absolute http or https URLs.
	LightStyleURL string
	DarkStyleURL  string
	// Attribution is DASHBOARD_MAP_ATTRIBUTION, shown as text, never HTML.
	Attribution string
}

// The default basemap: OpenFreeMap's public styles (no key, no sign-up).
const (
	DefaultMapStyleLight  = "https://tiles.openfreemap.org/styles/positron"
	DefaultMapStyleDark   = "https://tiles.openfreemap.org/styles/dark"
	DefaultMapAttribution = "OpenFreeMap"
)

// clone returns a copy that shares no slice with u.
func (u UISettings) clone() UISettings {
	u.InternalNoisePathPrefixes = slices.Clone(u.InternalNoisePathPrefixes)
	u.InternalNoiseServicePatterns = slices.Clone(u.InternalNoiseServicePatterns)
	return u
}

// AgentSettings name the one agent the dashboard streams from. The agent
// registry (internal/agents) also lists it, beside the agents the v3
// variables define.
type AgentSettings struct {
	// URL is the agent's base URL; empty means no agent is configured.
	URL string
	// Token is the agent's bearer token. It is a credential: never log it.
	Token string
	// ID is the agent's ID in API paths.
	ID string
	// ConnectTimeout bounds connecting and waiting for the agent's answer.
	ConnectTimeout time.Duration
	// StreamIdleTimeout ends a stream the agent stops sending on.
	StreamIdleTimeout time.Duration
}

// Configured reports whether an agent URL was set.
func (a AgentSettings) Configured() bool { return a.URL != "" }

// Store engines.
const (
	StoreSQLite   = "sqlite"
	StorePostgres = "postgres"
)

// StoreSettings choose the state store. SQLite needs nothing else;
// PostgreSQL is used only when chosen, with its URL given explicitly.
type StoreSettings struct {
	// Engine is StoreSQLite (the default) or StorePostgres.
	Engine string
	// DatabaseURL is the PostgreSQL connection URL. It is a credential:
	// never log it.
	DatabaseURL string
	// DatabaseURLFile is an absolute path to a file holding the URL, for a
	// secrets mount. When set it wins over DatabaseURL.
	DatabaseURLFile string
	// Schema holds the tables, "public" by default.
	Schema string
	// MaxConns bounds the connection pool.
	MaxConns int32
	// ConnectTimeout bounds one connection attempt.
	ConnectTimeout time.Duration
	// StatementTimeout bounds one statement on the database server.
	StatementTimeout time.Duration
	// StartupTimeout bounds how long the start keeps retrying an
	// unreachable database before readiness reports it.
	StartupTimeout time.Duration
}

// Cookie security modes of DASHBOARD_COOKIE_SECURE.
const (
	CookieSecureAuto   = "auto"
	CookieSecureAlways = "always"
	CookieSecureNever  = "never"
)

// SessionSettings say how long sign-in sessions last and how their cookie
// is marked.
type SessionSettings struct {
	// IdleTimeout ends a session not used for this long.
	IdleTimeout time.Duration
	// MaxAge ends a session this long after sign-in.
	MaxAge time.Duration
	// CookieSecure is auto (Secure over HTTPS, as the request or the
	// proxy's X-Forwarded-Proto shows), always or never.
	CookieSecure string
}

// OIDCSettings configure OpenID Connect sign-in. It is off unless the
// issuer is set; local sign-in always stays available.
type OIDCSettings struct {
	// Issuer is the provider's issuer URL; "" turns OpenID Connect off.
	Issuer   string
	ClientID string
	// ClientSecretFile is an absolute path to a file holding the client
	// secret; "" makes a public client that relies on PKCE alone. The
	// secret is never read from the environment.
	ClientSecretFile string
	Scopes           []string
	GroupsClaim      string
	// RoleMap maps a provider group to a role; empty leaves roles to
	// administrators.
	RoleMap map[string]string
	// AutoCreate creates a viewer at the first sign-in of an account
	// no user is linked to.
	AutoCreate bool
	// PublicURL is the dashboard's address as browsers reach it, with the
	// base path and without a trailing slash, such as
	// https://dashboard.example.com/logs.
	PublicURL string
	// MobileRedirects are the redirects the mobile app may ask to return
	// to, compared exactly.
	MobileRedirects []string
}

// Enabled reports whether OpenID Connect sign-in is configured.
func (o OIDCSettings) Enabled() bool { return o.Issuer != "" }

// CallbackURL is the redirect URI to register at the provider.
func (o OIDCSettings) CallbackURL() string { return o.PublicURL + "/api/v1/auth/oidc/callback" }

func (o OIDCSettings) clone() OIDCSettings {
	o.Scopes = slices.Clone(o.Scopes)
	o.MobileRedirects = slices.Clone(o.MobileRedirects)
	o.RoleMap = maps.Clone(o.RoleMap)
	return o
}

// ProxySettings say which reverse proxies the dashboard believes.
type ProxySettings struct {
	// Trusted are the peers whose forwarded headers count
	// (DASHBOARD_TRUSTED_PROXIES); empty trusts none.
	Trusted proxyheaders.Trusted
	// ForwardedUserHeader names the header a trusted proxy sets to the
	// signed-in user's name (DASHBOARD_FORWARDED_USER_HEADER); "" is off.
	ForwardedUserHeader string
}

// Config is the validated configuration. The zero value is not useful; get
// one from Load.
type Config struct {
	listenAddr          string
	dataDir             string
	stateDir            string
	logLevel            slog.Level
	shutdownTimeout     time.Duration
	maxRequestBodyBytes int64
	webDir              string
	setupTokenFile      string
	secretKeyFile       string
	allowPrivateHooks   bool
	streamMaxDuration   time.Duration
	session             SessionSettings
	proxy               ProxySettings
	oidc                OIDCSettings
	agent               AgentSettings
	store               StoreSettings
	retention           RetentionSettings
	archive             ArchiveSettings
	geoip               GeoIPSettings
	auditRetention      time.Duration
	updateChecks        bool
	ui                  UISettings
	uiFixed             []string
	warnings            []string
}

// RetentionSettings are the summary retention values the environment sets
// (DASHBOARD_RETENTION_MINUTE, _HOUR and _DAY). Zero means not set: the
// value then comes from the settings an administrator saved, or the
// default. A value set here is fixed and cannot be changed through the API.
type RetentionSettings struct {
	Minute, Hour, Day time.Duration
	// AlertHistory is DASHBOARD_RETENTION_ALERT_HISTORY (T13.4): how long
	// triggered alerts and their deliveries are kept.
	AlertHistory time.Duration
}

// Default summary retention, and the bounds of each value. They match
// analytics.DefaultRetention and analytics.RetentionBounds.
const (
	DefaultRetentionMinute = 7 * 24 * time.Hour
	DefaultRetentionHour   = 90 * 24 * time.Hour
	DefaultRetentionDay    = 365 * 24 * time.Hour
	// DefaultRetentionAlertHistory matches analytics.DefaultRetention.
	DefaultRetentionAlertHistory = 90 * 24 * time.Hour
)

// AlertHistoryRetentionBounds are the shortest and longest alert history
// retention, as analytics.AlertHistoryBounds.
var AlertHistoryRetentionBounds = [2]time.Duration{24 * time.Hour, 3650 * 24 * time.Hour}

// RetentionBounds are the shortest and longest value of each retention
// variable, minute, hour and day in that order.
var RetentionBounds = [3][2]time.Duration{
	{time.Hour, 90 * 24 * time.Hour},
	{24 * time.Hour, 730 * 24 * time.Hour},
	{24 * time.Hour, 3650 * 24 * time.Hour},
}

// Retention is the summary retention the environment fixes.
func (c Config) Retention() RetentionSettings { return c.retention }

// ArchiveSettings are the raw archive values the environment sets
// (DASHBOARD_ARCHIVE_ENABLED, _MAX_AGE and _MAX_BYTES). Unset means not
// fixed: the value then comes from the settings an administrator saved, or
// the default (off, 3 days, 1 GiB). A value set here cannot be changed
// through the API.
type ArchiveSettings struct {
	Enabled  *bool
	MaxAge   time.Duration
	MaxBytes int64
}

// Bounds of the archive variables; they match the archive package's.
const (
	ArchiveMinAge   = time.Hour
	ArchiveMaxAge   = 7 * 24 * time.Hour
	ArchiveMinBytes = 16 << 20
	ArchiveMaxBytes = 1 << 40
)

// Archive is the raw archive configuration the environment fixes.
func (c Config) Archive() ArchiveSettings { return c.archive }

// GeoIPSettings say where client locations come from.
type GeoIPSettings struct {
	// Enabled turns location lookups on (DASHBOARD_GEOIP_ENABLED, v3
	// GEOIP_LOOKUP_ENABLED); on by default, as in v3.
	Enabled bool
	// LocalDBPath is a local, read-only MMDB file (DASHBOARD_GEOIP_LOCAL_DB_PATH,
	// v3 GEOIP_LOCAL_DB_PATH); "" means none. A missing or bad file is
	// reported by the GeoIP status and never stops the start.
	LocalDBPath string
	// ReloadInterval is how often the file is checked for a replacement
	// (DASHBOARD_GEOIP_RELOAD_INTERVAL), one minute by default.
	ReloadInterval time.Duration
	// Providers are the remote providers asked, in order, for public
	// addresses the local file does not know (DASHBOARD_GEOIP_PROVIDERS,
	// v3 GEOIP_PROVIDER_URLS and GEOIP_PROVIDER_BASE_URL). None unless
	// configured: unlike v3, ipwho.is is not asked by default.
	Providers []GeoIPProvider
	// LookupTimeout bounds one provider request (DASHBOARD_GEOIP_LOOKUP_TIMEOUT,
	// v3 GEOIP_LOOKUP_TIMEOUT_MS), 3.5s by default.
	LookupTimeout time.Duration
	// LookupConcurrency bounds provider requests in flight
	// (DASHBOARD_GEOIP_LOOKUP_CONCURRENCY, v3 GEOIP_LOOKUP_CONCURRENCY).
	LookupConcurrency int
	// MaxRemoteLookups caps provider lookups per batch
	// (DASHBOARD_GEOIP_LOOKUP_MAX_IPS, v3 GEOIP_LOOKUP_MAX_IPS).
	MaxRemoteLookups int
	// InternalRanges are extra prefixes kept off every lookup, as private
	// addresses are (DASHBOARD_GEOIP_INTERNAL_CIDRS, also
	// GEOIP_INTERNAL_CIDRS; #207).
	InternalRanges []netip.Prefix
	// CacheTTL keeps found places (DASHBOARD_GEOIP_CACHE_TTL, v3
	// GEOIP_LOOKUP_CACHE_TTL_MS), one hour by default.
	CacheTTL time.Duration
	// UnknownCacheTTL keeps addresses no source knows
	// (DASHBOARD_GEOIP_UNKNOWN_CACHE_TTL, v3 GEOIP_UNKNOWN_CACHE_TTL_MS),
	// five minutes by default (#232).
	UnknownCacheTTL time.Duration
	// CacheMaxEntries caps the cache (DASHBOARD_GEOIP_CACHE_MAX_ENTRIES, v3
	// GEOIP_LOOKUP_CACHE_MAX_ENTRIES), 10,000 by default.
	CacheMaxEntries int
	// Breakdown counts places by service and router at ingestion
	// (DASHBOARD_GEO_BREAKDOWN), on by default; it needs a local file.
	Breakdown bool
	// Cities also counts regions and cities (DASHBOARD_GEO_CITIES), off by
	// default; it needs Breakdown and a City database.
	Cities bool
}

// GeoIPProvider is one configured remote provider.
type GeoIPProvider struct {
	// Kind is ipwhois, internetdata or ip2location.
	Kind string
	// BaseURL is its address; "" means the provider's own.
	BaseURL string
	// KeyFile holds IP2Location's API key (DASHBOARD_GEOIP_IP2LOCATION_KEY_FILE);
	// "" is its keyless mode. The key itself is never read from the
	// environment.
	KeyFile string
}

// GeoIP is the location lookup configuration.
func (c Config) GeoIP() GeoIPSettings {
	g := c.geoip
	g.InternalRanges = slices.Clone(g.InternalRanges)
	g.Providers = slices.Clone(g.Providers)
	return g
}

// Audit log retention (DASHBOARD_AUDIT_RETENTION): how long audit events
// are kept, from one day to ten years.
var (
	DefaultAuditRetention = 365 * 24 * time.Hour
	AuditRetentionBounds  = [2]time.Duration{24 * time.Hour, 3650 * 24 * time.Hour}
)

// AuditRetention is how long audit events are kept.
func (c Config) AuditRetention() time.Duration { return c.auditRetention }

// ListenAddr is the host:port the server binds, ":3000" by default.
func (c Config) ListenAddr() string { return c.listenAddr }

// DataDir is the data volume, "/data" by default. v3 kept dashboard.db
// directly in it, so v4 only looks there for v3 files and never writes
// next to them; its own state lives in StateDir.
func (c Config) DataDir() string { return c.dataDir }

// StateDir is the dashboard's own v4 state directory, <DataDir>/v4/dashboard
// unless DASHBOARD_STATE_DIR sets it.
func (c Config) StateDir() string { return c.stateDir }

// LogLevel is the lowest level written to the log.
func (c Config) LogLevel() slog.Level { return c.logLevel }

// UpdateChecks is DASHBOARD_UPDATE_CHECKS (T23.2): whether the dashboard
// reads public release metadata from GitHub to report new and minimum safe
// releases. On by default; off makes no request at all.
func (c Config) UpdateChecks() bool { return c.updateChecks }

// ShutdownTimeout bounds how long in-flight requests may run after SIGINT or
// SIGTERM before their connections are closed.
func (c Config) ShutdownTimeout() time.Duration { return c.shutdownTimeout }

// MaxRequestBodyBytes is the largest request body the API reads.
func (c Config) MaxRequestBodyBytes() int64 { return c.maxRequestBodyBytes }

// WebDir is the directory holding the web app's production build
// (dashboard/dist), served under the base path. "" serves the API alone.
func (c Config) WebDir() string { return c.webDir }

// SetupTokenFile is an operator-supplied file holding the setup token for
// the first administrator (DASHBOARD_SETUP_TOKEN_FILE). "" means the
// server generates the token in its state directory.
func (c Config) SetupTokenFile() string { return c.setupTokenFile }

// SecretKeyFile is an operator-supplied file holding the key that
// encrypts authenticator secrets (DASHBOARD_SECRET_KEY_FILE): base64 of 32
// random bytes. "" means the server generates the key in its state
// directory. The key is never read from the environment or the database.
func (c Config) SecretKeyFile() string { return c.secretKeyFile }

// AlertAllowPrivateWebhooks lets alert notifications reach private and
// local addresses and plain http URLs (ALERT_ALLOW_PRIVATE_WEBHOOKS, kept
// from v3). It is off by default: notifications go only to public
// addresses over https.
func (c Config) AlertAllowPrivateWebhooks() bool { return c.allowPrivateHooks }

// StreamMaxDuration is the longest a log stream stays open before it ends
// with reason timeout and the client reconnects.
func (c Config) StreamMaxDuration() time.Duration { return c.streamMaxDuration }

// Proxy returns the trusted proxies and the forwarded user header.
func (c Config) Proxy() ProxySettings { return c.proxy }

// Session returns the sign-in session settings.
func (c Config) Session() SessionSettings { return c.session }

// OIDC returns the OpenID Connect sign-in settings.
func (c Config) OIDC() OIDCSettings { return c.oidc.clone() }

// Agent returns the configured agent.
func (c Config) Agent() AgentSettings { return c.agent }

// Store returns the state store settings.
func (c Config) Store() StoreSettings { return c.store }

// UI returns a copy of the web app settings.
func (c Config) UI() UISettings { return c.ui.clone() }

// UIFixed names, as the API contract spells them (refreshIntervalMs,
// maxLogRows), the web client settings an environment variable sets. An
// administrator can change the others through PATCH /api/v1/settings.
func (c Config) UIFixed() []string { return slices.Clone(c.uiFixed) }

// Warnings lists retired settings that were set and are now ignored, and
// deprecated ones that are still read, such as PORT. Log them at start so
// an operator sees what to change.
func (c Config) Warnings() []string { return slices.Clone(c.warnings) }

// FieldError is a problem with one environment variable.
type FieldError struct {
	Name   string // the variable that was read
	Value  string // what it held
	Reason string
}

func (e *FieldError) Error() string {
	return fmt.Sprintf("%s=%q: %s", e.Name, e.Value, e.Reason)
}

const (
	defaultPort            = "3000"
	defaultDataDir         = "/data"
	defaultWebDir          = "/app/web"
	defaultShutdownTimeout = 15 * time.Second
	defaultMaxBodyBytes    = 1 << 20
	maxMaxBodyBytes        = 64 << 20
	defaultAgentID         = "agent-1"
	defaultConnectTimeout  = 5 * time.Second
	defaultIdleTimeout     = 30 * time.Second
	defaultStreamDuration  = 30 * time.Minute
	defaultDBMaxConns      = 10
	defaultDBConnect       = 10 * time.Second
	defaultDBStatement     = 30 * time.Second
	defaultDBStartup       = 60 * time.Second
)

// v3 listed the routes the dashboard polls; v4 serves everything under
// /api/v1/. The v3 prefixes stay so a v3 dashboard behind the same Traefik
// is still hidden during a migration.
var defaultNoisePathPrefixes = []string{
	"/api/v1/",
	"/api/system/resources",
	"/api/logs/status",
	"/api/location",
	"/api/dashboard/agents/check-status",
}

var defaultNoiseServicePatterns = []string{"dashboard", "agent", "traefik-log-dashboard", "log-dashboard"}

// retired names are read only to warn that they no longer do anything.
var retired = []struct{ name, reason string }{
	{"DASHBOARD_DENSITY", "the density setting was dropped in v4"},
	{"UI_DENSITY", "the density setting was dropped in v4"},
	{"ALERTS_API_KEY", "alert changes need a signed-in user or an API token with alerts:write (decision B4)"},
	{"ALERT_SCHEDULER_INTERVAL_MS", "the alert scheduler evaluates each window as it closes, every minute for threshold rules"},
	{"ALERT_FETCH_LINES", "alerts read the whole window from summaries instead of a log tail"},
}

// loader reads variables and collects every problem.
type loader struct {
	env      func(string) (string, bool)
	errs     []error
	warnings []string
}

// lookup returns the first non-empty value among names, v4 name first, and
// the name it came from. An empty value counts as unset, as it did in v3.
func (l *loader) lookup(names ...string) (value, from string, ok bool) {
	for _, n := range names {
		if v, set := l.env(n); set && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v), n, true
		}
	}
	return "", "", false
}

func (l *loader) fail(name, value, format string, args ...any) {
	l.errs = append(l.errs, &FieldError{Name: name, Value: value, Reason: fmt.Sprintf(format, args...)})
}

func (l *loader) str(def string, names ...string) string {
	if v, _, ok := l.lookup(names...); ok {
		return v
	}
	return def
}

func (l *loader) boolean(def bool, names ...string) bool {
	v, from, ok := l.lookup(names...)
	if !ok {
		return def
	}
	switch strings.ToLower(v) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	}
	l.fail(from, v, "want one of 1, true, yes, on, 0, false, no, off")
	return def
}

func (l *loader) integer(def, lo, hi int64, names ...string) int64 {
	v, from, ok := l.lookup(names...)
	if !ok {
		return def
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		l.fail(from, v, "want a whole number")
		return def
	}
	if n < lo || n > hi {
		l.fail(from, v, "want a number from %d to %d", lo, hi)
		return def
	}
	return n
}

func (l *loader) duration(def, lo, hi time.Duration, names ...string) time.Duration {
	v, from, ok := l.lookup(names...)
	if !ok {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		l.fail(from, v, "want a duration such as 15s or 1m")
		return def
	}
	if d < lo || d > hi {
		l.fail(from, v, "want a duration from %s to %s", lo, hi)
		return def
	}
	return d
}

// geoCacheTTL reads a GeoIP cache lifetime from 1s to 24h: the v4 name as
// a duration such as 5m, or else the v3 name in milliseconds.
func (l *loader) geoCacheTTL(def time.Duration, v4, v3ms string) time.Duration {
	if _, _, ok := l.lookup(v4); ok {
		return l.duration(def, time.Second, 24*time.Hour, v4)
	}
	return time.Duration(l.integer(def.Milliseconds(), 1000, 86_400_000, v3ms)) * time.Millisecond
}

// internalRanges reads a comma-separated list of prefixes.
func (l *loader) internalRanges(names ...string) []netip.Prefix {
	v, from, ok := l.lookup(names...)
	if !ok {
		return nil
	}
	p, err := geo.ParseInternalRanges(v)
	if err != nil {
		l.fail(from, v, "%v", err)
		return nil
	}
	return p
}

// retentionValue reads a retention variable: a Go duration such as 36h,
// or whole days such as 7d. ok is false when it is unset or bad.
func (l *loader) retentionValue(name string, bounds [2]time.Duration) (time.Duration, bool) {
	v, from, ok := l.lookup(name)
	if !ok {
		return 0, false
	}
	var d time.Duration
	var err error
	if days, found := strings.CutSuffix(v, "d"); found {
		var n int64
		if n, err = strconv.ParseInt(days, 10, 64); err == nil && n > 0 && n <= 100_000 {
			d = time.Duration(n) * 24 * time.Hour
		} else if err == nil {
			err = errors.New("out of range")
		}
	} else {
		d, err = time.ParseDuration(v)
	}
	if err != nil {
		l.fail(from, v, "want a duration such as 7d or 36h")
		return 0, false
	}
	if d < bounds[0] || d > bounds[1] || d%time.Millisecond != 0 {
		l.fail(from, v, "want a duration from %s to %s", bounds[0], bounds[1])
		return 0, false
	}
	return d, true
}

// retention reads the retention variables. With the defaults in place of
// the unset ones, minute rows must be kept no longer than hour rows and
// hour rows no longer than day rows, so a stored value can always fall
// back to the defaults.
func (l *loader) retention() RetentionSettings {
	var r RetentionSettings
	names := [3]string{"DASHBOARD_RETENTION_MINUTE", "DASHBOARD_RETENTION_HOUR", "DASHBOARD_RETENTION_DAY"}
	defs := [3]time.Duration{DefaultRetentionMinute, DefaultRetentionHour, DefaultRetentionDay}
	eff := defs
	for i, dst := range []*time.Duration{&r.Minute, &r.Hour, &r.Day} {
		if d, ok := l.retentionValue(names[i], RetentionBounds[i]); ok {
			*dst, eff[i] = d, d
		}
	}
	if eff[0] > eff[1] {
		l.fail(names[0], eff[0].String(), "want at most the hour retention (%s)", eff[1])
	}
	if eff[1] > eff[2] {
		l.fail(names[1], eff[1].String(), "want at most the day retention (%s)", eff[2])
	}
	if d, ok := l.retentionValue("DASHBOARD_RETENTION_ALERT_HISTORY", AlertHistoryRetentionBounds); ok {
		r.AlertHistory = d
	}
	return r
}

// archive reads the raw archive variables.
func (l *loader) archive() ArchiveSettings {
	var a ArchiveSettings
	if v, from, ok := l.lookup("DASHBOARD_ARCHIVE_ENABLED"); ok {
		switch strings.ToLower(v) {
		case "1", "true", "yes", "on":
			on := true
			a.Enabled = &on
		case "0", "false", "no", "off":
			off := false
			a.Enabled = &off
		default:
			l.fail(from, v, "want one of 1, true, yes, on, 0, false, no, off")
		}
	}
	if d, ok := l.retentionValue("DASHBOARD_ARCHIVE_MAX_AGE", [2]time.Duration{ArchiveMinAge, ArchiveMaxAge}); ok {
		a.MaxAge = d
	}
	if v, from, ok := l.lookup("DASHBOARD_ARCHIVE_MAX_BYTES"); ok {
		n, err := parseBytes(v)
		switch {
		case err != nil:
			l.fail(from, v, "want a size such as 1GiB, 512MiB or a number of bytes")
		case n < ArchiveMinBytes || n > ArchiveMaxBytes:
			l.fail(from, v, "want a size from 16MiB to 1TiB")
		default:
			a.MaxBytes = n
		}
	}
	return a
}

// parseBytes reads a byte count: a whole number, optionally followed by
// KiB, MiB, GiB or TiB.
func parseBytes(v string) (int64, error) {
	mult := int64(1)
	for _, u := range []struct {
		suffix string
		mult   int64
	}{{"KiB", 1 << 10}, {"MiB", 1 << 20}, {"GiB", 1 << 30}, {"TiB", 1 << 40}} {
		if n, ok := strings.CutSuffix(v, u.suffix); ok {
			v, mult = strings.TrimSpace(n), u.mult
			break
		}
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 || n > (1<<62)/mult {
		return 0, errors.New("not a size")
	}
	return n * mult, nil
}

// auditRetention reads DASHBOARD_AUDIT_RETENTION, such as 365d.
func (l *loader) auditRetention() time.Duration {
	if d, ok := l.retentionValue("DASHBOARD_AUDIT_RETENTION", AuditRetentionBounds); ok {
		return d
	}
	return DefaultAuditRetention
}

func (l *loader) list(def []string, names ...string) []string {
	v, _, ok := l.lookup(names...)
	if !ok {
		return slices.Clone(def)
	}
	var out []string
	for item := range strings.SplitSeq(v, ",") {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	if len(out) == 0 {
		return slices.Clone(def)
	}
	return out
}

func (l *loader) listenAddr() string {
	if v, from, ok := l.lookup("DASHBOARD_LISTEN_ADDR"); ok {
		if _, port, err := net.SplitHostPort(v); err != nil || !validPort(port) {
			l.fail(from, v, "want host:port or :port, such as :3000")
		}
		return v
	}
	v, _, ok := l.lookup("PORT")
	if !ok {
		return ":" + defaultPort
	}
	if !validPort(v) {
		l.fail("PORT", v, "want a port from 1 to 65535")
		return ":" + defaultPort
	}
	// The agent reads PORT too, so one environment file with PORT gives
	// both services the same port (#217).
	l.warnings = append(l.warnings, "PORT is deprecated for the dashboard and will be removed; set DASHBOARD_LISTEN_ADDR=:"+v+
		" instead. The agent reads PORT too, so one environment file with PORT gives both services the same port.")
	return ":" + v
}

// Session defaults: a session ends after 12 hours unused or 30 days after
// sign-in.
const (
	defaultSessionIdle   = 12 * time.Hour
	defaultSessionMaxAge = 30 * 24 * time.Hour
)

func (l *loader) session() SessionSettings {
	s := SessionSettings{
		IdleTimeout:  l.duration(defaultSessionIdle, 5*time.Minute, 30*24*time.Hour, "DASHBOARD_SESSION_IDLE_TIMEOUT"),
		MaxAge:       l.duration(defaultSessionMaxAge, time.Hour, 365*24*time.Hour, "DASHBOARD_SESSION_MAX_AGE"),
		CookieSecure: CookieSecureAuto,
	}
	if s.IdleTimeout > s.MaxAge {
		l.fail("DASHBOARD_SESSION_IDLE_TIMEOUT", s.IdleTimeout.String(), "want at most DASHBOARD_SESSION_MAX_AGE (%s)", s.MaxAge)
	}
	if v, from, ok := l.lookup("DASHBOARD_COOKIE_SECURE"); ok {
		switch v = strings.ToLower(v); v {
		case CookieSecureAuto, CookieSecureAlways, CookieSecureNever:
			s.CookieSecure = v
		default:
			l.fail(from, v, "want one of auto, always, never")
		}
	}
	return s
}

// proxy reads the trusted proxies and the forwarded user header, which
// needs at least one trusted proxy.
func (l *loader) proxy() ProxySettings {
	var p ProxySettings
	if v, from, ok := l.lookup("DASHBOARD_TRUSTED_PROXIES"); ok {
		t, err := proxyheaders.Parse(v)
		if err != nil {
			l.fail(from, v, "%v", err)
		}
		p.Trusted = t
	}
	if v, from, ok := l.lookup("DASHBOARD_FORWARDED_USER_HEADER"); ok {
		switch err := proxyheaders.CheckUserHeader(v); {
		case err != nil:
			l.fail(from, v, "%v", err)
		case p.Trusted.Len() == 0:
			l.fail(from, v, "needs DASHBOARD_TRUSTED_PROXIES: the header counts only from a trusted proxy")
		default:
			p.ForwardedUserHeader = http.CanonicalHeaderKey(v)
		}
	}
	return p
}

// oidc reads the OpenID Connect settings. With an issuer set, the client
// ID and the public URL are required; without one, any other OIDC
// variable stops the start, so a half-done setup is never silently off.
func (l *loader) oidc(base string) OIDCSettings {
	o := OIDCSettings{
		Issuer:           strings.TrimSuffix(l.str("", "DASHBOARD_OIDC_ISSUER"), "/"),
		ClientID:         l.str("", "DASHBOARD_OIDC_CLIENT_ID"),
		ClientSecretFile: l.str("", "DASHBOARD_OIDC_CLIENT_SECRET_FILE"),
		Scopes:           l.list([]string{"openid", "profile", "email"}, "DASHBOARD_OIDC_SCOPES"),
		GroupsClaim:      l.str("groups", "DASHBOARD_OIDC_GROUPS_CLAIM"),
		AutoCreate:       l.boolean(false, "DASHBOARD_OIDC_AUTO_CREATE"),
		PublicURL:        strings.TrimSuffix(l.str("", "DASHBOARD_PUBLIC_URL"), "/"),
		MobileRedirects:  l.list(nil, "DASHBOARD_OIDC_MOBILE_REDIRECTS"),
	}
	if v, from, ok := l.lookup("DASHBOARD_OIDC_ROLE_MAP"); ok {
		o.RoleMap = map[string]string{}
		for pair := range strings.SplitSeq(v, ",") {
			group, role, found := strings.Cut(strings.TrimSpace(pair), "=")
			group, role = strings.TrimSpace(group), strings.TrimSpace(role)
			if !found || group == "" || (role != "viewer" && role != "operator" && role != "admin") {
				l.fail(from, v, "want group=role pairs separated by commas, with role viewer, operator or admin")
				break
			}
			o.RoleMap[group] = role
		}
	}
	if !o.Enabled() {
		for _, name := range []string{"DASHBOARD_OIDC_CLIENT_ID", "DASHBOARD_OIDC_CLIENT_SECRET_FILE",
			"DASHBOARD_OIDC_ROLE_MAP", "DASHBOARD_OIDC_AUTO_CREATE", "DASHBOARD_OIDC_MOBILE_REDIRECTS"} {
			if v, _, ok := l.lookup(name); ok {
				l.fail(name, v, "set DASHBOARD_OIDC_ISSUER to use OpenID Connect")
			}
		}
		return OIDCSettings{}
	}
	if u, err := url.Parse(o.Issuer); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" ||
		u.RawQuery != "" || u.Fragment != "" {
		l.fail("DASHBOARD_OIDC_ISSUER", o.Issuer, "want the provider's issuer URL, such as https://id.example.com/realms/main")
	}
	if o.ClientID == "" {
		l.fail("DASHBOARD_OIDC_ISSUER", o.Issuer, "set DASHBOARD_OIDC_CLIENT_ID too")
	}
	if o.ClientSecretFile != "" && !filepath.IsAbs(o.ClientSecretFile) {
		l.fail("DASHBOARD_OIDC_CLIENT_SECRET_FILE", o.ClientSecretFile, "want an absolute path to a file holding the client secret")
	}
	if u, err := url.Parse(o.PublicURL); o.PublicURL == "" || err != nil || (u.Scheme != "https" && u.Scheme != "http") ||
		u.Host == "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil || strings.TrimSuffix(u.Path, "/") != base {
		l.fail("DASHBOARD_PUBLIC_URL", o.PublicURL, "want the dashboard's address with its base path (%q), such as https://dashboard.example.com%s", base, base)
	}
	for _, r := range o.MobileRedirects {
		if !validAppRedirect(r) {
			l.fail("DASHBOARD_OIDC_MOBILE_REDIRECTS", r, "want an https URL or a private-use scheme in reverse-DNS form, such as com.example.app:/callback")
		}
	}
	return o
}

// validAppRedirect accepts a claimed https redirect or a private-use URI
// scheme in reverse-DNS form (RFC 8252 section 7), without a fragment.
func validAppRedirect(r string) bool {
	u, err := url.Parse(r)
	if err != nil || u.Fragment != "" || u.User != nil {
		return false
	}
	switch {
	case u.Scheme == "https":
		return u.Host != ""
	case strings.Contains(u.Scheme, "."):
		return u.Host == "" && u.Path != ""
	}
	return false
}

// mapSettings reads the basemap settings. The OpenFreeMap credit is the
// default only while both styles are OpenFreeMap's own.
func (l *loader) mapSettings() MapSettings {
	m := MapSettings{
		Enabled:       l.boolean(true, "DASHBOARD_MAP_ENABLED"),
		LightStyleURL: l.styleURL(DefaultMapStyleLight, "DASHBOARD_MAP_STYLE_LIGHT"),
		DarkStyleURL:  l.styleURL(DefaultMapStyleDark, "DASHBOARD_MAP_STYLE_DARK"),
	}
	def := ""
	if m.LightStyleURL == DefaultMapStyleLight && m.DarkStyleURL == DefaultMapStyleDark {
		def = DefaultMapAttribution
	}
	m.Attribution = l.str(def, "DASHBOARD_MAP_ATTRIBUTION")
	if len(m.Attribution) > 512 || strings.ContainsFunc(m.Attribution, unicode.IsControl) {
		l.fail("DASHBOARD_MAP_ATTRIBUTION", m.Attribution, "want plain text of at most 512 bytes")
		m.Attribution = def
	}
	return m
}

// styleURL reads a basemap style address: an absolute http or https URL
// with a host and no user name or password.
func (l *loader) styleURL(def, name string) string {
	v, _, ok := l.lookup(name)
	if !ok {
		return def
	}
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || len(v) > 2048 {
		l.fail(name, v, "want an absolute http or https URL of at most 2048 bytes, without a user name or password")
		return def
	}
	return v
}

func (l *loader) geoip() GeoIPSettings {
	g := GeoIPSettings{
		Enabled:           l.boolean(true, "DASHBOARD_GEOIP_ENABLED", "GEOIP_LOOKUP_ENABLED"),
		LocalDBPath:       l.str("", "DASHBOARD_GEOIP_LOCAL_DB_PATH", "GEOIP_LOCAL_DB_PATH"),
		ReloadInterval:    l.duration(time.Minute, 10*time.Second, 24*time.Hour, "DASHBOARD_GEOIP_RELOAD_INTERVAL"),
		LookupTimeout:     geo.DefaultLookupTimeout,
		LookupConcurrency: int(l.integer(geo.DefaultConcurrency, 1, 64, "DASHBOARD_GEOIP_LOOKUP_CONCURRENCY", "GEOIP_LOOKUP_CONCURRENCY")),
		MaxRemoteLookups:  int(l.integer(geo.DefaultMaxRemoteLookups, 1, 2000, "DASHBOARD_GEOIP_LOOKUP_MAX_IPS", "GEOIP_LOOKUP_MAX_IPS")),
		Providers:         l.geoipProviders(),
		InternalRanges:    l.internalRanges("DASHBOARD_GEOIP_INTERNAL_CIDRS", "GEOIP_INTERNAL_CIDRS"),
		CacheTTL:          l.geoCacheTTL(geo.DefaultCacheTTL, "DASHBOARD_GEOIP_CACHE_TTL", "GEOIP_LOOKUP_CACHE_TTL_MS"),
		UnknownCacheTTL:   l.geoCacheTTL(geo.DefaultUnknownCacheTTL, "DASHBOARD_GEOIP_UNKNOWN_CACHE_TTL", "GEOIP_UNKNOWN_CACHE_TTL_MS"),
		CacheMaxEntries: int(l.integer(geo.DefaultCacheMaxEntries, 100, 200_000,
			"DASHBOARD_GEOIP_CACHE_MAX_ENTRIES", "GEOIP_LOOKUP_CACHE_MAX_ENTRIES")),
		Breakdown: l.boolean(true, "DASHBOARD_GEO_BREAKDOWN"),
		Cities:    l.boolean(false, "DASHBOARD_GEO_CITIES"),
	}
	if _, _, ok := l.lookup("DASHBOARD_GEOIP_LOOKUP_TIMEOUT"); ok {
		g.LookupTimeout = l.duration(g.LookupTimeout, 250*time.Millisecond, 15*time.Second, "DASHBOARD_GEOIP_LOOKUP_TIMEOUT")
	} else {
		g.LookupTimeout = time.Duration(l.integer(3500, 250, 15000, "GEOIP_LOOKUP_TIMEOUT_MS")) * time.Millisecond
	}
	if v, from, ok := l.lookup("DASHBOARD_GEOIP_IP2LOCATION_KEY_FILE"); ok {
		used := false
		for i := range g.Providers {
			if g.Providers[i].Kind == string(geo.KindIP2Location) {
				g.Providers[i].KeyFile, used = filepath.Clean(v), true
			}
		}
		switch {
		case !filepath.IsAbs(v):
			l.fail(from, v, "want an absolute path to a file holding the IP2Location key")
		case !used:
			l.fail(from, v, "add ip2location to DASHBOARD_GEOIP_PROVIDERS to use a key")
		}
	}
	return g
}

// geoipProviders reads DASHBOARD_GEOIP_PROVIDERS: kinds in the order to
// ask them, each optionally with its address (kind=https://host), or
// "none". Without it, v3's GEOIP_PROVIDER_URLS or GEOIP_PROVIDER_BASE_URL
// still name providers, each read by the adapter its host needs. With
// none of them set, no provider is asked.
func (l *loader) geoipProviders() []GeoIPProvider {
	var out []GeoIPProvider
	add := func(from, item string, p GeoIPProvider) {
		if _, err := geo.NewProvider(geo.Spec{Kind: geo.Kind(p.Kind), BaseURL: p.BaseURL}, nil); err != nil {
			l.fail(from, item, "%s", err)
			return
		}
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	if v, from, ok := l.lookup("DASHBOARD_GEOIP_PROVIDERS"); ok {
		if strings.EqualFold(v, "none") {
			return nil
		}
		for _, item := range l.list(nil, "DASHBOARD_GEOIP_PROVIDERS") {
			kind, base, _ := strings.Cut(item, "=")
			add(from, item, GeoIPProvider{Kind: strings.ToLower(strings.TrimSpace(kind)), BaseURL: strings.TrimSpace(base)})
		}
		return out
	}
	_, from, _ := l.lookup("GEOIP_PROVIDER_URLS", "GEOIP_PROVIDER_BASE_URL")
	for _, item := range l.list(nil, "GEOIP_PROVIDER_URLS", "GEOIP_PROVIDER_BASE_URL") {
		kind := geo.KindIPWhoIs
		if u, err := url.Parse(item); err == nil {
			for k, def := range geo.DefaultBaseURL {
				if d, _ := url.Parse(def); d != nil && strings.EqualFold(u.Hostname(), d.Hostname()) {
					kind = k
				}
			}
		}
		add(from, item, GeoIPProvider{Kind: string(kind), BaseURL: item})
	}
	return out
}

// setupTokenFile reads DASHBOARD_SETUP_TOKEN_FILE, an absolute path. The
// token itself is never accepted from the environment.
func (l *loader) setupTokenFile() string {
	v, from, ok := l.lookup("DASHBOARD_SETUP_TOKEN_FILE")
	if !ok {
		return ""
	}
	if !filepath.IsAbs(v) {
		l.fail(from, v, "want an absolute path to a file holding the setup token")
		return ""
	}
	return filepath.Clean(v)
}

// secretKeyFile reads DASHBOARD_SECRET_KEY_FILE, an absolute path. The
// key itself is never accepted from the environment.
func (l *loader) secretKeyFile() string {
	v, from, ok := l.lookup("DASHBOARD_SECRET_KEY_FILE")
	if !ok {
		return ""
	}
	if !filepath.IsAbs(v) {
		l.fail(from, v, "want an absolute path to a file holding the secret key")
		return ""
	}
	return filepath.Clean(v)
}

// stateDir reads DASHBOARD_STATE_DIR, which must be an absolute path, and
// falls back to a v4 subdirectory of the data directory.
func (l *loader) stateDir(dataDir string) string {
	v, from, ok := l.lookup("DASHBOARD_STATE_DIR")
	if !ok {
		return filepath.Join(dataDir, "v4", "dashboard")
	}
	if !filepath.IsAbs(v) {
		l.fail(from, v, "want an absolute path, such as /data/v4/dashboard")
	}
	return filepath.Clean(v)
}

func validPort(p string) bool {
	n, err := strconv.Atoi(p)
	return err == nil && n >= 1 && n <= 65535
}

func (l *loader) logLevel() slog.Level {
	v, from, ok := l.lookup("DASHBOARD_LOG_LEVEL")
	if !ok {
		return slog.LevelInfo
	}
	switch strings.ToLower(v) {
	case "debug":
		return slog.LevelDebug
	case "info":
		return slog.LevelInfo
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	}
	l.fail(from, v, "want debug, info, warn or error")
	return slog.LevelInfo
}

// basePath accepts the contract's ClientSettings.basePath form: segments of
// letters, digits and . _ ~ -, each after a "/". Trailing slashes are
// dropped, so "/tld/" and "/tld" mean the same subpath and "/" means the
// root. /api and paths under it are refused, because the API owns them.
func (l *loader) basePath() string {
	v, from, ok := l.lookup("DASHBOARD_BASE_PATH", "BASE_PATH", "VITE_BASE_PATH")
	if !ok {
		return ""
	}
	p := strings.TrimRight(v, "/")
	if !validBasePath(p) {
		l.fail(from, v, "want a path that starts with /, such as /dashboard, made of letters, digits and . _ ~ -")
		return ""
	}
	if p == "/api" || strings.HasPrefix(p, "/api/") {
		l.fail(from, v, "want a path outside /api, which the API uses")
		return ""
	}
	return p
}

// validBasePath checks a base path without its trailing slash: "" or one
// or more "/segment", where a segment is not "." or "..".
func validBasePath(p string) bool {
	if p == "" {
		return true
	}
	if !strings.HasPrefix(p, "/") {
		return false
	}
	for seg := range strings.SplitSeq(p[1:], "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
		for i := 0; i < len(seg); i++ {
			c := seg[i]
			ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
				c == '.' || c == '_' || c == '~' || c == '-'
			if !ok {
				return false
			}
		}
	}
	return true
}

// webDir reads DASHBOARD_WEB_DIR. "off" serves the API alone; an empty
// value counts as unset, as for every other variable.
func (l *loader) webDir() string {
	v := l.str(defaultWebDir, "DASHBOARD_WEB_DIR")
	if strings.EqualFold(v, "off") {
		return ""
	}
	return v
}

// agent reads the single agent's settings. The v3 names (AGENT_API_URL and
// the rest) are read by internal/agents, which turns them into registry
// entries.
func (l *loader) agent() AgentSettings {
	a := AgentSettings{
		URL:               l.agentURL(),
		Token:             l.str("", "DASHBOARD_AGENT_TOKEN"),
		ID:                l.str(defaultAgentID, "DASHBOARD_AGENT_ID"),
		ConnectTimeout:    l.duration(defaultConnectTimeout, time.Second/10, time.Minute, "DASHBOARD_AGENT_CONNECT_TIMEOUT"),
		StreamIdleTimeout: l.duration(defaultIdleTimeout, time.Second, 10*time.Minute, "DASHBOARD_STREAM_IDLE_TIMEOUT"),
	}
	if !validID(a.ID) {
		l.fail("DASHBOARD_AGENT_ID", a.ID, "want 1 to 64 letters, digits, underscores or dashes, starting with a letter or digit")
	}
	if a.Token != "" && a.URL == "" {
		l.fail("DASHBOARD_AGENT_TOKEN", "[redacted]", "set DASHBOARD_AGENT_URL too")
	}
	return a
}

// agentURL accepts an http or https URL with a host and no user
// information, query or fragment, so a credential can only travel in the
// token setting.
func (l *loader) agentURL() string {
	v, from, ok := l.lookup("DASHBOARD_AGENT_URL")
	if !ok {
		return ""
	}
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
		u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		shown := v
		if err == nil && (u.User != nil || u.RawQuery != "" || u.Fragment != "") {
			// These parts can hold a credential, so the value is not shown.
			shown = "[redacted]"
		}
		l.fail(from, shown, "want an http or https URL with a host and no user, query or fragment, such as http://agent:5000")
		return ""
	}
	return v
}

// storeSettings reads the engine choice. A database URL given while the
// engine is SQLite, or none given for PostgreSQL, stops the start, so the
// engine is never guessed from what happens to be set.
func (l *loader) storeSettings() StoreSettings {
	s := StoreSettings{
		Engine:           strings.ToLower(l.str(StoreSQLite, "DASHBOARD_STORE")),
		DatabaseURL:      l.str("", "DASHBOARD_DATABASE_URL"),
		DatabaseURLFile:  l.str("", "DASHBOARD_DATABASE_URL_FILE"),
		Schema:           l.str("public", "DASHBOARD_DATABASE_SCHEMA"),
		MaxConns:         int32(l.integer(defaultDBMaxConns, 1, 1000, "DASHBOARD_DATABASE_MAX_CONNS")),
		ConnectTimeout:   l.duration(defaultDBConnect, time.Second, 5*time.Minute, "DASHBOARD_DATABASE_CONNECT_TIMEOUT"),
		StatementTimeout: l.duration(defaultDBStatement, time.Second, time.Hour, "DASHBOARD_DATABASE_STATEMENT_TIMEOUT"),
		StartupTimeout:   l.duration(defaultDBStartup, time.Second, time.Hour, "DASHBOARD_DATABASE_STARTUP_TIMEOUT"),
	}
	hasURL := s.DatabaseURL != "" || s.DatabaseURLFile != ""
	switch s.Engine {
	case StoreSQLite:
		if s.DatabaseURL != "" {
			l.fail("DASHBOARD_DATABASE_URL", "[redacted]", "set DASHBOARD_STORE=postgres to use a database; SQLite needs no URL")
		}
		if s.DatabaseURLFile != "" {
			l.fail("DASHBOARD_DATABASE_URL_FILE", s.DatabaseURLFile, "set DASHBOARD_STORE=postgres to use a database; SQLite needs no URL")
		}
	case StorePostgres:
		if !hasURL {
			l.fail("DASHBOARD_STORE", s.Engine, "set DASHBOARD_DATABASE_URL or DASHBOARD_DATABASE_URL_FILE for PostgreSQL")
		}
		if s.DatabaseURLFile != "" && !filepath.IsAbs(s.DatabaseURLFile) {
			l.fail("DASHBOARD_DATABASE_URL_FILE", s.DatabaseURLFile, "want an absolute path, such as /run/secrets/dashboard-database-url")
		}
		if !validSchema(s.Schema) {
			l.fail("DASHBOARD_DATABASE_SCHEMA", s.Schema, "want 1 to 63 lower-case letters, digits or underscores, not starting with a digit or pg_")
		}
	default:
		l.fail("DASHBOARD_STORE", s.Engine, "want sqlite or postgres")
	}
	return s
}

// validSchema matches the PostgreSQL engine's schema rule.
func validSchema(name string) bool {
	if name == "" || len(name) > 63 || strings.HasPrefix(name, "pg_") || (name[0] >= '0' && name[0] <= '9') {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		ok := c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_'
		if !ok {
			return false
		}
	}
	return true
}

// validID applies the contract's Id pattern, ^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$.
func validID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		alnum := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
		if !alnum && (i == 0 || (c != '_' && c != '-')) {
			return false
		}
	}
	return true
}

// Load reads and checks every setting. On error the returned Config is the
// zero value and the error joins one FieldError per bad variable.
func Load(env func(string) (string, bool)) (Config, error) {
	l := &loader{env: env}
	dataDir := l.str(defaultDataDir, "DASHBOARD_DATA_DIR", "DATA_DIR")
	base := l.basePath()
	c := Config{
		listenAddr:          l.listenAddr(),
		dataDir:             dataDir,
		stateDir:            l.stateDir(dataDir),
		logLevel:            l.logLevel(),
		shutdownTimeout:     l.duration(defaultShutdownTimeout, time.Second/10, 10*time.Minute, "DASHBOARD_SHUTDOWN_TIMEOUT"),
		maxRequestBodyBytes: l.integer(defaultMaxBodyBytes, 1024, maxMaxBodyBytes, "DASHBOARD_MAX_REQUEST_BODY_BYTES"),
		webDir:              l.webDir(),
		setupTokenFile:      l.setupTokenFile(),
		secretKeyFile:       l.secretKeyFile(),
		allowPrivateHooks:   l.boolean(false, "ALERT_ALLOW_PRIVATE_WEBHOOKS"),
		streamMaxDuration:   l.duration(defaultStreamDuration, time.Second, 24*time.Hour, "DASHBOARD_STREAM_MAX_DURATION"),
		session:             l.session(),
		proxy:               l.proxy(),
		oidc:                l.oidc(base),
		agent:               l.agent(),
		store:               l.storeSettings(),
		retention:           l.retention(),
		archive:             l.archive(),
		geoip:               l.geoip(),
		auditRetention:      l.auditRetention(),
		updateChecks:        l.boolean(true, "DASHBOARD_UPDATE_CHECKS"),
		ui: UISettings{
			BasePath:                     base,
			BaseDomain:                   l.str("", "DASHBOARD_BASE_DOMAIN", "BASE_DOMAIN", "VITE_BASE_DOMAIN"),
			ShowDemoPage:                 l.boolean(true, "DASHBOARD_SHOW_DEMO_PAGE", "SHOW_DEMO_PAGE"),
			SkipIntroPage:                l.boolean(false, "DASHBOARD_SKIP_INTRO"),
			RefreshIntervalMs:            l.integer(5000, 250, 3_600_000, "DASHBOARD_REFRESH_INTERVAL_MS", "REFRESH_INTERVAL_MS"),
			MaxLogsDisplay:               l.integer(1000, 1, 100_000, "DASHBOARD_MAX_LOGS_DISPLAY", "MAX_LOGS_DISPLAY"),
			MaxHistoryLoad:               l.integer(5000, 1, 1_000_000, "DASHBOARD_MAX_HISTORY_LOAD", "MAX_HISTORY_LOAD"),
			TrafficTopItemsLimit:         l.integer(10, 3, 200, "DASHBOARD_TRAFFIC_TOP_ITEMS_LIMIT"),
			ParserTrendWindowMinutes:     l.integer(30, 15, 30, "DASHBOARD_PARSER_TREND_WINDOW_MINUTES"),
			AgentsEnvOnly:                l.boolean(false, "DASHBOARD_AGENTS_ENV_ONLY"),
			HideInternalTrafficDefault:   l.boolean(true, "DASHBOARD_HIDE_INTERNAL_TRAFFIC_DEFAULT"),
			InternalNoisePathPrefixes:    l.list(defaultNoisePathPrefixes, "DASHBOARD_INTERNAL_NOISE_PATH_PREFIXES"),
			InternalNoiseServicePatterns: l.list(defaultNoiseServicePatterns, "DASHBOARD_INTERNAL_NOISE_SERVICE_PATTERNS"),
		},
	}
	for _, f := range []struct {
		field string
		names []string
	}{
		{"maxLogRows", []string{"DASHBOARD_MAX_LOGS_DISPLAY", "MAX_LOGS_DISPLAY"}},
		{"refreshIntervalMs", []string{"DASHBOARD_REFRESH_INTERVAL_MS", "REFRESH_INTERVAL_MS"}},
	} {
		if _, _, ok := l.lookup(f.names...); ok {
			c.uiFixed = append(c.uiFixed, f.field)
		}
	}
	c.ui.Geography = c.geoip.Enabled && c.geoip.LocalDBPath != ""
	c.ui.GeoBreakdown = c.ui.Geography && c.geoip.Breakdown
	c.ui.GeoCities = c.ui.GeoBreakdown && c.geoip.Cities
	c.ui.Map = l.mapSettings()
	c.ui.CountryOutlines = l.boolean(false, "DASHBOARD_COUNTRY_OUTLINES")
	c.warnings = append(c.warnings, l.warnings...)
	for _, r := range retired {
		if _, _, ok := l.lookup(r.name); ok {
			c.warnings = append(c.warnings, fmt.Sprintf("%s is ignored: %s", r.name, r.reason))
		}
	}
	if len(l.errs) > 0 {
		return Config{}, fmt.Errorf("invalid configuration: %w", errors.Join(l.errs...))
	}
	return c, nil
}
