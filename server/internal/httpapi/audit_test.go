package httpapi_test

import (
	"context"
	"database/sql"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/audit"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/identity"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/sqlite"
)

// wrongPassword is a synthetic wrong password for refused sign-ins.
const wrongPassword = "synthetic-wrong-password"

// auditStep is one security action driven through the real API, with the
// one audit event it must leave.
type auditStep struct {
	action  audit.Action
	outcome string
	run     func(t *testing.T) (targetID string)
}

// scenario drives every audited action of the account API in turn and
// keeps every secret the requests carried.
type scenario struct {
	x       *site
	steps   []auditStep
	secrets []string
}

func newScenario(t *testing.T) *scenario {
	c := &clock{t: time.Date(2026, 12, 23, 12, 0, 5, 0, time.UTC)}
	x := newSite(t, siteOptions{clock: c})
	sc := &scenario{x: x, secrets: []string{adminPassword, userPassword, newPassword, x.setup}}
	var admin, viewer []*http.Cookie
	var user gen.User
	var tok newToken
	var secret []byte
	var codes []string
	keep := func(cookies []*http.Cookie) []*http.Cookie {
		for _, ck := range cookies {
			sc.secrets = append(sc.secrets, ck.Value)
		}
		return cookies
	}
	expect := func(t *testing.T, w interface{ Result() *http.Response }, want int, what string) {
		t.Helper()
		if got := w.Result().StatusCode; got != want {
			t.Fatalf("%s = %d, want %d", what, got, want)
		}
	}
	patch := func(t *testing.T, body map[string]any) string {
		t.Helper()
		expect(t, x.do(t, http.MethodPatch, "/api/v1/users/"+user.Id, body, admin), http.StatusOK, "change user")
		return user.Id
	}
	adminID := func(t *testing.T) string {
		t.Helper()
		st, err := x.store.Setup().State(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return st.AdminUserID
	}
	sc.steps = []auditStep{
		{audit.SetupCompleted, audit.Success, func(t *testing.T) string { return adminID(t) }},
		{audit.LoginSucceeded, audit.Success, func(t *testing.T) string {
			admin = keep(x.signIn(t, adminName, adminPassword))
			return adminID(t)
		}},
		{audit.LoginFailed, audit.Failure, func(t *testing.T) string {
			expect(t, x.trySignIn(t, adminName, wrongPassword), http.StatusUnauthorized, "wrong password")
			sc.secrets = append(sc.secrets, wrongPassword)
			return adminID(t)
		}},
		{audit.UserCreated, audit.Success, func(t *testing.T) string {
			user = x.createUser(t, admin, userName, userPassword)
			return user.Id
		}},
		{audit.UserRoleChanged, audit.Success, func(t *testing.T) string { return patch(t, map[string]any{"role": "operator"}) }},
		{audit.GrantAdded, audit.Success, func(t *testing.T) string { return patch(t, map[string]any{"grants": []string{"logs:export"}}) }},
		{audit.GrantRemoved, audit.Success, func(t *testing.T) string { return patch(t, map[string]any{"grants": []string{}}) }},
		{audit.UserDisabled, audit.Success, func(t *testing.T) string { return patch(t, map[string]any{"disabled": true}) }},
		{audit.UserEnabled, audit.Success, func(t *testing.T) string { return patch(t, map[string]any{"disabled": false}) }},
		{audit.UserPasswordReset, audit.Success, func(t *testing.T) string { return patch(t, map[string]any{"password": newPassword}) }},
		{audit.PasswordChanged, audit.Success, func(t *testing.T) string {
			viewer = keep(x.signIn(t, userName, newPassword))
			expect(t, x.do(t, http.MethodPost, "/api/v1/me/password",
				map[string]string{"currentPassword": newPassword, "newPassword": userPassword}, viewer),
				http.StatusNoContent, "change own password")
			return user.Id
		}},
		{audit.TokenCreated, audit.Success, func(t *testing.T) string {
			tok = x.createToken(t, admin, map[string]any{"name": "synthetic-token", "scopes": []string{"logs:read"}})
			// The token reads tld_<id>_<secret>; the secret may itself hold "_".
			sc.secrets = append(sc.secrets, tok.Token, strings.TrimPrefix(tok.Token, "tld_"+tok.Id+"_"))
			return tok.Id
		}},
		{audit.TokenRevoked, audit.Success, func(t *testing.T) string {
			expect(t, x.do(t, http.MethodDelete, "/api/v1/me/tokens/"+tok.Id, nil, admin), http.StatusNoContent, "revoke token")
			return tok.Id
		}},
		{audit.SessionRevoked, audit.Success, func(t *testing.T) string {
			other := keep(x.signIn(t, adminName, adminPassword))
			current := decodeBody[gen.Session](t, x.do(t, http.MethodGet, "/api/v1/sessions/current", nil, other).Body.Bytes())
			expect(t, x.do(t, http.MethodDelete, "/api/v1/sessions/"+current.Id, nil, admin), http.StatusNoContent, "revoke session")
			return current.Id
		}},
		{audit.TOTPEnrolled, audit.Success, func(t *testing.T) string {
			var text string
			text, secret, codes = enrollAdmin(t, x, c, admin)
			sc.secrets = append(append(sc.secrets, text), codes...)
			return adminID(t)
		}},
		{audit.RecoveryCodesRegenerated, audit.Success, func(t *testing.T) string {
			w := x.do(t, http.MethodPost, "/api/v1/me/recovery-codes", map[string]string{"totpCode": totpAt(secret, c.now())}, admin)
			expect(t, w, http.StatusOK, "regenerate recovery codes")
			codes = decodeBody[gen.RecoveryCodes](t, w.Body.Bytes()).Codes
			sc.secrets = append(sc.secrets, codes...)
			c.add(identity.TOTPPeriod)
			return adminID(t)
		}},
		{audit.RecoveryCodeUsed, audit.Success, func(t *testing.T) string {
			w := x.do(t, http.MethodPost, "/api/v1/sessions", map[string]string{
				"username": adminName, "password": adminPassword, "recoveryCode": codes[0]}, nil)
			expect(t, w, http.StatusCreated, "sign in with a recovery code")
			keep(w.Result().Cookies())
			return adminID(t)
		}},
		{audit.TOTPDisabled, audit.Success, func(t *testing.T) string {
			expect(t, x.do(t, http.MethodPost, "/api/v1/me/totp/disable", map[string]string{
				"password": adminPassword, "totpCode": totpAt(secret, c.now())}, admin), http.StatusNoContent, "disable authenticator")
			c.add(identity.TOTPPeriod)
			return adminID(t)
		}},
		{audit.SettingsChanged, audit.Success, func(t *testing.T) string {
			expect(t, x.do(t, http.MethodPatch, retentionPath, map[string]any{"dayRetentionMs": 200 * 24 * time.Hour.Milliseconds()}, admin),
				http.StatusOK, "change retention")
			return "retention"
		}},
		{audit.Logout, audit.Success, func(t *testing.T) string {
			current := decodeBody[gen.Session](t, x.do(t, http.MethodGet, "/api/v1/sessions/current", nil, viewer).Body.Bytes())
			expect(t, x.do(t, http.MethodDelete, "/api/v1/sessions/current", nil, viewer), http.StatusNoContent, "sign out")
			return current.Id
		}},
		{audit.TOTPReset, audit.Success, func(t *testing.T) string {
			var text string
			text, secret, codes = enrollAdmin(t, x, c, admin)
			sc.secrets = append(append(sc.secrets, text), codes...)
			expect(t, x.do(t, http.MethodPatch, "/api/v1/users/"+user.Id, map[string]any{"role": "admin"}, admin), http.StatusOK, "promote")
			second := keep(x.signIn(t, userName, userPassword))
			expect(t, x.do(t, http.MethodDelete, "/api/v1/users/"+adminID(t)+"/totp", nil, second), http.StatusNoContent, "reset authenticator")
			admin = keep(x.signIn(t, adminName, adminPassword))
			return adminID(t)
		}},
		{audit.UserDeleted, audit.Success, func(t *testing.T) string {
			expect(t, x.do(t, http.MethodDelete, "/api/v1/users/"+user.Id, nil, admin), http.StatusNoContent, "delete user")
			return user.Id
		}},
	}
	return sc
}

// events returns every event of the action, newest first.
func (x *site) events(t *testing.T, action audit.Action) []store.AuditEvent {
	t.Helper()
	list, err := x.store.Audit().List(context.Background(), store.AuditQuery{Action: string(action), Limit: store.MaxAuditPage})
	if err != nil {
		t.Fatal(err)
	}
	return list
}

// TestAuditEventsForSecurityActions drives each security action through
// the real handler and expects exactly one new audit event for it, with
// its target and outcome.
func TestAuditEventsForSecurityActions(t *testing.T) {
	sc := newScenario(t)
	covered := map[audit.Action]bool{}
	for _, step := range sc.steps {
		before := len(sc.x.events(t, step.action))
		if step.action == audit.SetupCompleted {
			before = 0 // setup ran when the site was made
		}
		target := step.run(t)
		events := sc.x.events(t, step.action)
		if len(events) != before+1 {
			t.Fatalf("%s: %d new audit events, want exactly 1", step.action, len(events)-before)
		}
		e := events[0]
		if e.TargetID != target || e.TargetKind != audit.TargetKind(step.action) || e.Outcome != step.outcome {
			t.Fatalf("%s: event %+v, want target %s %q and outcome %s", step.action, e, audit.TargetKind(step.action), target, step.outcome)
		}
		if e.ActorKind == "" || e.IPPrefix == "" || e.RequestID == "" || e.At.IsZero() {
			t.Fatalf("%s: event %+v lacks its actor, network, request or time", step.action, e)
		}
		covered[step.action] = true
	}
	// Every action of the catalog has a row here, in TestAuditOIDCEvents,
	// which needs a provider, in TestAuditArchiveEvents or in
	// TestAgentTokenNeverReturned.
	oidc := []audit.Action{audit.OIDCLoginSucceeded, audit.OIDCLoginFailed, audit.OIDCLinked,
		audit.ArchiveExported, audit.ArchiveSettingsChanged, audit.ArchivePurged,
		audit.AgentCreated, audit.AgentUpdated, audit.AgentDeleted, audit.AgentsImported, audit.AgentsExported}
	for _, a := range audit.Actions() {
		if !covered[a] && !slices.Contains(oidc, a) {
			t.Errorf("action %s has no row in the scenario", a)
		}
	}
}

// TestAuditOIDCEvents covers the actions of OpenID Connect sign-in.
func TestAuditOIDCEvents(t *testing.T) {
	x := newOIDCSite(t, oidcOptions{autoCreate: true})
	x.idp.SignInAs(alice)
	u := x.signedIn(t, x.oidcSignIn(t, ""))
	for _, a := range []audit.Action{audit.OIDCLoginSucceeded, audit.UserCreated} {
		if l := x.events(t, a); len(l) != 1 || l[0].TargetID != u.Id {
			t.Fatalf("%s after the first OpenID Connect sign-in: %+v", a, l)
		}
	}
	x.idp.Deny()
	refused(t, x.oidcSignIn(t, ""), "access_denied")
	l := x.events(t, audit.OIDCLoginFailed)
	if len(l) != 1 || l[0].Outcome != audit.Failure || !strings.Contains(string(l[0].Details), "access_denied") {
		t.Fatalf("refused OpenID Connect sign-in: %+v", l)
	}
}

// TestAuditNoSecrets drives every action, then looks for each secret the
// requests carried in every stored event and every log line.
func TestAuditNoSecrets(t *testing.T) {
	sc := newScenario(t)
	for _, step := range sc.steps {
		step.run(t)
	}
	list, err := sc.x.store.Audit().List(context.Background(), store.AuditQuery{Limit: store.MaxAuditPage})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) < len(sc.steps) {
		t.Fatalf("only %d audit events stored", len(list))
	}
	var rows strings.Builder
	for _, e := range list {
		for _, f := range []string{e.ID, e.ActorKind, e.ActorID, e.Action, e.TargetKind, e.TargetID, e.Outcome,
			e.RequestID, e.IPPrefix, string(e.Details)} {
			rows.WriteString(f)
			rows.WriteByte('\n')
		}
	}
	stored, logs := rows.String(), sc.x.logs.String()
	headers := []string{"Authorization", "P-Access-Token", "Bearer ", "Cookie"}
	for _, s := range append(slices.Clone(headers), sc.secrets...) {
		if s == "" {
			continue
		}
		if strings.Contains(stored, s) {
			t.Errorf("an audit event holds %q", s)
		}
		if !slices.Contains(headers, s) && strings.Contains(logs, s) {
			t.Errorf("a log line holds the secret %q", s)
		}
	}
	for _, h := range []string{"Authorization", "P-Access-Token"} {
		if strings.Contains(logs, h+":") || strings.Contains(logs, h+"=") {
			t.Errorf("a log line holds the %s header", h)
		}
	}
}

// TestAuditReadRequiresPermission lets administrators read the audit log
// and nobody else.
func TestAuditReadRequiresPermission(t *testing.T) {
	x := newSite(t)
	admin := x.signIn(t, adminName, adminPassword)
	x.createUser(t, admin, userName, userPassword)
	viewer := x.signIn(t, userName, userPassword)
	if w := x.do(t, http.MethodGet, "/api/v1/audit-events", nil, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("no credential = %d %s", w.Code, w.Body)
	}
	if w := x.do(t, http.MethodGet, "/api/v1/audit-events", nil, viewer); w.Code != http.StatusForbidden {
		t.Fatalf("viewer = %d %s", w.Code, w.Body)
	}
	w := x.do(t, http.MethodGet, "/api/v1/audit-events", nil, admin)
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("admin = %d %q %s", w.Code, w.Header().Get("Cache-Control"), w.Body)
	}
	page := decodeBody[gen.AuditEventPage](t, w.Body.Bytes())
	if len(page.Items) == 0 || page.Items[0].Action != gen.AuditAction(audit.LoginSucceeded) {
		t.Fatalf("admin page = %+v", page)
	}
	// An administrator's API token needs audit:read among its scopes.
	tok := x.createToken(t, admin, map[string]any{"name": "synthetic-token", "scopes": []string{"users:read"}})
	if w := x.withToken(t, http.MethodGet, "/api/v1/audit-events", "Authorization", bearer(tok.Token), nil); w.Code != http.StatusForbidden {
		t.Fatalf("token without audit:read = %d %s", w.Code, w.Body)
	}
	tok = x.createToken(t, admin, map[string]any{"name": "synthetic-token-2", "scopes": []string{"audit:read"}})
	if w := x.withToken(t, http.MethodGet, "/api/v1/audit-events", "Authorization", bearer(tok.Token), nil); w.Code != http.StatusOK {
		t.Fatalf("token with audit:read = %d %s", w.Code, w.Body)
	}
	// A viewer can't put audit:read on a token.
	if w := x.do(t, http.MethodPost, "/api/v1/me/tokens", map[string]any{"name": "synthetic-token-3",
		"scopes": []string{"audit:read"}}, viewer); w.Code != http.StatusUnprocessableEntity && w.Code != http.StatusForbidden {
		t.Fatalf("viewer token with audit:read = %d %s", w.Code, w.Body)
	}
}

// TestAuditCursorPagination pages through the log with a filter and sees
// every matching event once, newest first.
func TestAuditCursorPagination(t *testing.T) {
	x := newSite(t)
	admin := x.signIn(t, adminName, adminPassword)
	for i := range 7 {
		if w := x.trySignIn(t, adminName, "synthetic-wrong-"+string(rune('a'+i))); w.Code != http.StatusUnauthorized {
			t.Fatalf("wrong password = %d", w.Code)
		}
	}
	seen := map[string]bool{}
	var last time.Time
	q := url.Values{"limit": {"3"}, "action": {string(audit.LoginFailed)}}
	for pages := 0; ; pages++ {
		if pages > 5 {
			t.Fatal("pagination does not end")
		}
		w := x.do(t, http.MethodGet, "/api/v1/audit-events?"+q.Encode(), nil, admin)
		if w.Code != http.StatusOK {
			t.Fatalf("page = %d %s", w.Code, w.Body)
		}
		page := decodeBody[gen.AuditEventPage](t, w.Body.Bytes())
		for _, e := range page.Items {
			if seen[e.Id] || e.Action != gen.AuditAction(audit.LoginFailed) {
				t.Fatalf("event %+v listed twice or unfiltered", e)
			}
			if at := e.At.Time; !last.IsZero() && at.After(last) {
				t.Fatalf("events not newest first: %v after %v", at, last)
			} else {
				last = at
			}
			seen[e.Id] = true
		}
		next, err := page.NextCursor.Get()
		if err != nil {
			break
		}
		q.Set("cursor", next)
	}
	if len(seen) != 7 {
		t.Fatalf("paged through %d events, want 7", len(seen))
	}
	for _, bad := range []string{"limit=0", "limit=1001", "cursor=nope", "action=user.exploded", "targetKind=alert",
		"actorId=%20", "from=yesterday"} {
		if w := x.do(t, http.MethodGet, "/api/v1/audit-events?"+bad, nil, admin); w.Code != http.StatusBadRequest {
			t.Errorf("%s = %d, want 400", bad, w.Code)
		}
	}
}

// TestAuditWriteFailureFailsMutation: when the audit entry of a change
// can't be stored, the change does not happen.
func TestAuditWriteFailureFailsMutation(t *testing.T) {
	x := newSite(t)
	admin := x.signIn(t, adminName, adminPassword)
	user := x.createUser(t, admin, userName, userPassword)
	// A trigger that refuses every audit insert stands in for a full or
	// broken audit table.
	db, err := sql.Open("sqlite", "file:"+filepath.Join(x.dir, sqlite.FileName)+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec(`CREATE TRIGGER audit_refuse BEFORE INSERT ON audit_events
		BEGIN SELECT RAISE(ABORT, 'synthetic audit failure'); END`); err != nil {
		t.Fatal(err)
	}
	if w := x.do(t, http.MethodPatch, "/api/v1/users/"+user.Id, map[string]any{"role": "admin"}, admin); w.Code < 500 {
		t.Fatalf("role change with a failing audit log = %d %s, want a server error", w.Code, w.Body)
	}
	if w := x.do(t, http.MethodDelete, "/api/v1/users/"+user.Id, nil, admin); w.Code < 500 {
		t.Fatalf("delete with a failing audit log = %d %s, want a server error", w.Code, w.Body)
	}
	u, err := x.store.Users().Get(context.Background(), user.Id)
	if err != nil || u.Role != store.RoleViewer {
		t.Fatalf("user after the failed changes = %+v, %v; want it unchanged", u, err)
	}
	// Refused sign-ins are recorded on their own: the refusal stands
	// even when its entry can't be written.
	if w := x.trySignIn(t, adminName, wrongPassword); w.Code != http.StatusUnauthorized {
		t.Fatalf("wrong password with a failing audit log = %d", w.Code)
	}
}

// TestAuditArchiveEvents: the raw archive's settings changes, purges and
// exports go to the audit log, with typed details only.
func TestAuditArchiveEvents(t *testing.T) {
	x := newSite(t, siteOptions{archive: true})
	admin := x.signIn(t, adminName, adminPassword)
	if w := x.do(t, http.MethodPatch, archiveSettingsPath, map[string]any{"enabled": true}, admin); w.Code != http.StatusOK {
		t.Fatalf("enable the archive = %d %s", w.Code, w.Body)
	}
	if w := x.do(t, http.MethodDelete, archiveSettingsPath+"/records?confirm=purge", nil, admin); w.Code != http.StatusAccepted {
		t.Fatalf("purge = %d %s", w.Code, w.Body)
	}
	set := x.events(t, audit.ArchiveSettingsChanged)
	if len(set) != 1 || set[0].TargetID != "archive" || set[0].TargetKind != audit.TargetSettings ||
		!strings.Contains(string(set[0].Details), `"fields":["enabled"]`) {
		t.Fatalf("archive settings change: %+v", set)
	}
	if p := x.events(t, audit.ArchivePurged); len(p) != 1 || p[0].ActorKind != audit.ActorUser || p[0].ActorID == "" {
		t.Fatalf("archive purge: %+v", p)
	}
	ev, err := audit.Event(context.Background(), audit.Entry{Action: audit.ArchiveExported, TargetID: "agent-1",
		Details: audit.Details{Format: "csv", Records: 3, Filters: []string{"status"}, QueryStrings: true}})
	if err != nil || ev.TargetKind != audit.TargetAgent {
		t.Fatalf("archive export entry = %+v, %v", ev, err)
	}
}
