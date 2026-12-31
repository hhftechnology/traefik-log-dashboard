package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/config"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/identity"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/session"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/statedir"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/postgres/pgtest"
)

const testPassword = "synthetic-password-0001"

// process is the dashboard's whole run in this process, with its output.
type process struct {
	t    *testing.T
	base string
	out  *os.File
	code chan int
	http *http.Client
}

// environment sets the variables of one start: a free port, a new data
// directory and no request to GitHub.
func environment(t *testing.T, vars map[string]string) (data, addr string) {
	t.Helper()
	data = t.TempDir()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr = ln.Addr().String()
	_ = ln.Close()
	all := map[string]string{"DASHBOARD_DATA_DIR": data, "DASHBOARD_LISTEN_ADDR": addr, "DASHBOARD_UPDATE_CHECKS": "off"}
	for k, v := range vars {
		all[k] = strings.ReplaceAll(v, "$DATA", data)
	}
	for k, v := range all {
		t.Setenv(k, v)
	}
	return data, addr
}

// output sends what run prints to a file.
func output(t *testing.T) *os.File {
	t.Helper()
	f, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	stdout, stderr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = f, f
	t.Cleanup(func() {
		os.Stdout, os.Stderr = stdout, stderr
		_ = f.Close()
	})
	return f
}

func printed(t *testing.T, f *os.File) string {
	t.Helper()
	b, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func start(t *testing.T, addr string) *process {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	p := &process{t: t, base: "http://" + addr + "/api/v1", out: output(t), code: make(chan int, 1),
		http: &http.Client{Jar: jar, Timeout: 10 * time.Second}}
	go func() { p.code <- run() }()
	for range 500 {
		if code, _ := p.try(http.MethodGet, "/health/live", nil); code == http.StatusOK {
			return p
		}
		select {
		case code := <-p.code:
			t.Fatalf("the dashboard ended with %d: %s", code, printed(t, p.out))
		case <-time.After(20 * time.Millisecond):
		}
	}
	t.Fatalf("the dashboard did not start: %s", printed(t, p.out))
	return nil
}

func (p *process) try(method, path string, body any) (int, []byte) {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			p.t.Fatal(err)
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(context.Background(), method, p.base+path, r)
	if err != nil {
		p.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.http.Do(req)
	if err != nil {
		return 0, nil
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

func (p *process) want(status int, method, path string, body any) []byte {
	p.t.Helper()
	code, b := p.try(method, path, body)
	if code != status {
		p.t.Fatalf("%s %s = %d %s, want %d", method, path, code, b, status)
	}
	return b
}

// signIn creates the first administrator from the setup token in token
// and signs in.
func (p *process) signIn(token string) {
	p.t.Helper()
	b, err := os.ReadFile(token)
	if err != nil {
		p.t.Fatal(err)
	}
	p.want(http.StatusCreated, http.MethodPost, "/setup",
		map[string]string{"setupToken": strings.TrimSpace(string(b)), "username": "synthetic-admin", "password": testPassword})
	p.want(http.StatusCreated, http.MethodPost, "/sessions", map[string]string{"username": "synthetic-admin", "password": testPassword})
}

// stop ends the dashboard as a container runtime does and returns what it
// printed.
func (p *process) stop() string {
	p.t.Helper()
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		p.t.Fatal(err)
	}
	select {
	case code := <-p.code:
		if code != 0 {
			p.t.Fatalf("the dashboard ended with %d: %s", code, printed(p.t, p.out))
		}
	case <-time.After(30 * time.Second):
		p.t.Fatal("the dashboard did not stop")
	}
	return printed(p.t, p.out)
}

// checksIn returns the readiness checks by name with their status.
func (p *process) checksIn() (ready int, byName map[string]string) {
	p.t.Helper()
	code, b := p.try(http.MethodGet, "/health/ready", nil)
	var report struct {
		Checks []struct{ Name, Status string }
	}
	if err := json.Unmarshal(b, &report); err != nil {
		p.t.Fatalf("readiness = %d %s", code, b)
	}
	byName = map[string]string{}
	for _, c := range report.Checks {
		byName[c.Name] = c.Status
	}
	return code, byName
}

// quietAgent answers every request of the dashboard with an error body.
func quietAgent(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":"unavailable","message":"synthetic"}`))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// TestRunServesEveryPart starts the dashboard as its container does, with
// its optional parts on, uses each part once and stops it.
func TestRunServesEveryPart(t *testing.T) {
	secret := filepath.Join(t.TempDir(), "oidc-secret")
	if err := os.WriteFile(secret, []byte("synthetic-client-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	agent := quietAgent(t)
	data, addr := environment(t, map[string]string{
		"DASHBOARD_AGENT_ID": "edge", "DASHBOARD_AGENT_URL": agent, "DASHBOARD_AGENT_TOKEN": "synthetic-agent-token-0123456789abcdef",
		"DASHBOARD_ARCHIVE_ENABLED": "true", "ALERT_ALLOW_PRIVATE_WEBHOOKS": "true", "DASHBOARD_TRUSTED_PROXIES": "127.0.0.0/8",
		"DASHBOARD_PUBLIC_URL": "https://logs.example.test", "DASHBOARD_OIDC_ISSUER": "https://127.0.0.1:9", "DASHBOARD_OIDC_CLIENT_ID": "dashboard",
		"DASHBOARD_OIDC_CLIENT_SECRET_FILE": secret, "DASHBOARD_COOKIE_SECURE": "never", "DASHBOARD_SHUTDOWN_TIMEOUT": "10s",
	})
	if err := os.WriteFile(filepath.Join(data, "dashboard.db"), []byte("synthetic v3 database"), 0o600); err != nil {
		t.Fatal(err)
	}
	p := start(t, addr)
	p.signIn(filepath.Join(data, "v4", "dashboard", identity.TokenFileName))

	if code, checks := p.checksIn(); code != http.StatusOK || checks["state"] != "ok" || checks["store"] != "ok" || checks["secret_key"] != "ok" ||
		checks["destination_secrets"] != "ok" || checks["alert_private_webhooks_allowed"] != "ok" || checks["archive"] != "ok" {
		t.Fatalf("readiness = %d %v", code, checks)
	}
	window := "?from=2026-01-02T10:00:00.000Z&to=2026-01-02T10:05:00.000Z"
	for _, path := range []string{"/agents", "/agents/edge", "/overview" + window, "/metrics/traffic" + window, "/settings", "/settings/archive",
		"/settings/retention", "/alerts/rules", "/alerts/history", "/audit-events", "/versions", "/releases/status", "/geography/status",
		"/users", "/sessions/current", "/auth/methods"} {
		p.want(http.StatusOK, http.MethodGet, path, nil)
	}
	if b := p.want(http.StatusOK, http.MethodGet, "/settings", nil); !strings.Contains(string(b), `"legacyDetected":true`) {
		t.Fatalf("settings do not carry the migration notice: %s", b)
	}

	// A registered agent is reached, changed and removed.
	var made struct{ ID string }
	body := map[string]any{"name": "added", "url": strings.Replace(agent, "127.0.0.1", "localhost", 1), "token": "synthetic-agent-token-fedcba9876543210"}
	if err := json.Unmarshal(p.want(http.StatusCreated, http.MethodPost, "/agents", body), &made); err != nil {
		t.Fatal(err)
	}
	for range 2 { // the second time with the connection kept from the first
		if code, b := p.try(http.MethodGet, "/agents/"+made.ID+"/system", nil); code < 500 {
			t.Fatalf("system report of an agent in trouble = %d %s", code, b)
		}
	}
	p.want(http.StatusOK, http.MethodPost, "/agents/"+made.ID+"/health/check", nil)
	p.want(http.StatusOK, http.MethodGet, "/agents/"+made.ID+"/health", nil)
	p.want(http.StatusOK, http.MethodPatch, "/agents/"+made.ID, map[string]any{"token": "synthetic-agent-token-00000000000000ff"})
	if code, b := p.try(http.MethodGet, "/agents/"+made.ID+"/system", nil); code < 500 {
		t.Fatalf("system report with a new token = %d %s", code, b)
	}
	p.want(http.StatusOK, http.MethodPatch, "/agents/"+made.ID, map[string]any{"enabled": false})
	if code, b := p.try(http.MethodGet, "/agents/"+made.ID+"/system", nil); code < 400 {
		t.Fatalf("system report of a disabled agent = %d %s", code, b)
	}
	p.want(http.StatusNoContent, http.MethodDelete, "/agents/"+made.ID, nil)
	p.want(http.StatusNotFound, http.MethodGet, "/agents/"+made.ID+"/system", nil)

	// A token may name an agent the dashboard knows, and no other.
	for id, want := range map[string]int{"edge": http.StatusCreated, "nobody": http.StatusUnprocessableEntity} {
		p.want(want, http.MethodPost, "/me/tokens", map[string]any{"name": "reads " + id, "scopes": []string{"agents:read"}, "agentIds": []string{id}})
	}
	p.want(http.StatusCreated, http.MethodPost, "/notifications/destinations",
		map[string]any{"name": "hook", "type": "webhook", "webhookUrl": "https://127.0.0.1:9/synthetic"})

	log := p.stop()
	for _, line := range []string{"trusted proxies set", "raw archive is on", "ALERT_ALLOW_PRIVATE_WEBHOOKS=true", `"msg":"stopped"`} {
		if !strings.Contains(log, line) {
			t.Errorf("the log lacks %q", line)
		}
	}
	for _, private := range []string{testPassword, "synthetic-client-secret", "synthetic-agent-token"} {
		if strings.Contains(log, private) {
			t.Errorf("the log shows %q", private)
		}
	}

	// Without its key file the next start serves on, and says what is lost.
	key, err := filepath.Glob(filepath.Join(data, "v4", "dashboard", "*key*"))
	if err != nil || len(key) != 1 {
		t.Fatalf("key files = %v %v", key, err)
	}
	if err := os.Remove(key[0]); err != nil {
		t.Fatal(err)
	}
	p = start(t, addr)
	if _, checks := p.checksIn(); checks["destination_secrets"] == "ok" {
		t.Errorf("readiness hides the lost key: %v", checks)
	}
	if log := p.stop(); !strings.Contains(log, "v4 state reused") {
		t.Errorf("second start: %s", log)
	}
}

// TestRunWithPostgres starts on PostgreSQL and seals a dump of it.
func TestRunWithPostgres(t *testing.T) {
	schema := pgtest.Schema(t)
	data, addr := environment(t, map[string]string{
		"DASHBOARD_STORE": "postgres", "DASHBOARD_DATABASE_URL": pgtest.DSN(t), "DASHBOARD_DATABASE_SCHEMA": schema,
	})
	p := start(t, addr)
	p.signIn(filepath.Join(data, "v4", "dashboard", identity.TokenFileName))
	if code, checks := p.checksIn(); code != http.StatusOK || checks["store"] != "ok" {
		t.Fatalf("readiness = %d %v", code, checks)
	}
	p.stop()

	env := map[string]string{"DASHBOARD_DATA_DIR": data, "DASHBOARD_STORE": "postgres", "DASHBOARD_DATABASE_URL": pgtest.DSN(t), "DASHBOARD_DATABASE_SCHEMA": schema}
	c := cli{t: t, env: env}
	dump := filepath.Join(t.TempDir(), "tld.dump")
	if code, _, stderr := c.run("backup", "--seal", dump); code != 1 || !strings.Contains(stderr, "seal failed") {
		t.Fatalf("seal without a dump = %d %q", code, stderr)
	}
	// The seal checks the archive's first bytes, not its content.
	if err := os.WriteFile(dump, append([]byte("PGDMP"), make([]byte, 64)...), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, stdout, stderr := c.run("backup", "--seal", dump); code != 0 || !strings.Contains(stdout, "dump sealed: engine postgres") {
		t.Fatalf("seal = %d %q %q", code, stdout, stderr)
	}
	if code, stdout, stderr := c.run("restore", "--in", dump); code != 0 || !strings.Contains(stdout, "pg_restore --clean") || strings.Contains(stdout, "another install") {
		t.Fatalf("restore = %d %q %q", code, stdout, stderr)
	}

	// Another install is told how to adopt the dump.
	other := t.TempDir()
	log, _ := newLog()
	if _, err := openState(context.Background(), options(other), func(string, httpapi.CheckFunc) {}, log); err != nil {
		t.Fatal(err)
	}
	env["DASHBOARD_DATA_DIR"] = other
	if code, _, stderr := c.run("restore", "--in", dump); code != 1 || !strings.Contains(stderr, "restore refused") {
		t.Fatalf("restore of another install's dump = %d %q", code, stderr)
	}
	if code, stdout, _ := c.run("restore", "--in", dump, "--accept-other-install"); code != 0 || !strings.Contains(stdout, "UPDATE "+schema+".store_identity") {
		t.Fatalf("restore of an accepted dump = %d %q", code, stdout)
	}
	env["DASHBOARD_DATABASE_URL"] = "postgres://nobody:synthetic@127.0.0.1:9/none?sslmode=disable"
	env["DASHBOARD_DATABASE_STARTUP_TIMEOUT"] = "1s"
	if code, _, stderr := c.run("backup", "--seal", dump); code != 1 || strings.Contains(stderr, "synthetic") {
		t.Fatalf("seal without a server = %d %q", code, stderr)
	}
}

// TestRunRefusesBadSettings: a setting that can't work ends the start with
// a message that names it, and an exit code that tells a wrong setting (2)
// from a failure (1).
func TestRunRefusesBadSettings(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = busy.Close() }()
	empty := filepath.Join(t.TempDir(), "empty")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	oidc := func(secret string) map[string]string {
		return map[string]string{"DASHBOARD_PUBLIC_URL": "https://logs.example.test", "DASHBOARD_OIDC_ISSUER": "https://127.0.0.1:9",
			"DASHBOARD_OIDC_CLIENT_ID": "dashboard", "DASHBOARD_OIDC_CLIENT_SECRET_FILE": secret}
	}
	for name, c := range map[string]struct {
		vars map[string]string
		code int
		says string
	}{
		"a value that is not valid": {map[string]string{"DASHBOARD_LOG_LEVEL": "loud"}, 2, "DASHBOARD_LOG_LEVEL"},
		"an agent list":             {map[string]string{"DASHBOARD_AGENTS_JSON": "{"}, 2, "DASHBOARD_AGENTS_JSON"},
		"state among v3 files":      {map[string]string{"DASHBOARD_STATE_DIR": "$DATA"}, 2, "unsafe state directory"},
		"the database URL file":     {map[string]string{"DASHBOARD_STORE": "postgres", "DASHBOARD_DATABASE_URL_FILE": "$DATA/none"}, 2, "store settings can't be used"},
		"the setup token file":      {map[string]string{"DASHBOARD_SETUP_TOKEN_FILE": "$DATA/none"}, 2, "setup token file cannot be used"},
		"no OpenID Connect secret":  {oidc("$DATA/none"), 2, "can't be read"},
		"an empty secret":           {oidc(empty), 2, "is empty"},
		"an address in use":         {map[string]string{"DASHBOARD_LISTEN_ADDR": busy.Addr().String()}, 1, "listen on"},
	} {
		t.Run(name, func(t *testing.T) {
			environment(t, c.vars)
			f := output(t)
			done := make(chan int, 1)
			go func() { done <- run() }()
			code := -1
			select {
			case code = <-done:
			case <-time.After(15 * time.Second):
				_ = syscall.Kill(os.Getpid(), syscall.SIGTERM) // it serves after all
				<-done
			}
			if code != c.code || !strings.Contains(printed(t, f), c.says) {
				t.Fatalf("run = %d, want %d and %q: %s", code, c.code, c.says, printed(t, f))
			}
		})
	}
}

// TestRunBesideAnotherDashboard: a second dashboard on the same state
// starts, so its readiness can say why it does not serve.
func TestRunBesideAnotherDashboard(t *testing.T) {
	data, addr := environment(t, nil)
	log, _ := newLog()
	st, err := openState(context.Background(), options(data), func(string, httpapi.CheckFunc) {}, log)
	if err != nil {
		t.Fatal(err)
	}
	release, err := statedir.HoldEngine(st)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	p := start(t, addr)
	if code, checks := p.checksIn(); code != http.StatusServiceUnavailable || checks["state_lock"] == "" || checks["state_lock"] == "ok" {
		t.Errorf("readiness = %d %v", code, checks)
	}
	p.want(http.StatusServiceUnavailable, http.MethodGet, "/setup", nil)
	p.want(http.StatusServiceUnavailable, http.MethodPost, "/setup",
		map[string]string{"setupToken": strings.Repeat("a", 43), "username": "synthetic-admin", "password": testPassword})
	p.stop()
}

func TestSessionOptionsFollowTheCookieSetting(t *testing.T) {
	for set, want := range map[string]session.Secure{"": session.SecureAuto, "auto": session.SecureAuto, "always": session.SecureAlways, "never": session.SecureNever} {
		cfg, err := config.Load(func(k string) (string, bool) { return set, k == "DASHBOARD_COOKIE_SECURE" && set != "" })
		if err != nil {
			t.Fatal(err)
		}
		if got := sessionOptions(cfg).Cookie.Secure; got != want {
			t.Errorf("DASHBOARD_COOKIE_SECURE=%q gives %v, want %v", set, got, want)
		}
	}
}

func TestCommandsRefuseWhatTheyCannotDo(t *testing.T) {
	data := t.TempDir()
	c := cli{t: t, env: map[string]string{"DASHBOARD_DATA_DIR": data}}
	out := filepath.Join(t.TempDir(), "b.db")
	refuse := func(code int, says string, args ...string) {
		t.Helper()
		if got, stdout, stderr := c.run(args...); got != code || !strings.Contains(stderr, says) {
			t.Errorf("%v = %d %q %q, want %d and %q", args, got, stdout, stderr, code, says)
		}
	}
	if code, stdout, _ := c.run("help"); code != 0 || !strings.Contains(stdout, "dashboard backup --out") || !strings.Contains(stdout, "admin") {
		t.Errorf("help = %d %q", code, stdout)
	}
	if _, ok := runCommand([]string{"serve"}, func(string) (string, bool) { return "", false }, io.Discard, io.Discard); ok {
		t.Error("an unknown word was taken as a subcommand")
	}
	refuse(1, "v4 state can't be used", "backup", "--out", out)
	refuse(1, "v4 state can't be used", "restore", "--in", out)
	refuse(1, "v4 state can't be used", "admin", "reset-password", "--user", "synthetic-admin")
	refuse(2, "usage", "restore")
	refuse(1, "does not verify", "backup", "--verify", out)
	c.env["DASHBOARD_STATE_DIR"] = data
	refuse(2, "unsafe state directory", "backup", "--out", out)
	delete(c.env, "DASHBOARD_STATE_DIR")

	log, _ := newLog()
	if _, err := openState(context.Background(), options(data), func(string, httpapi.CheckFunc) {}, log); err != nil {
		t.Fatal(err)
	}
	refuse(1, "backup failed", "backup", "--out", out)
	refuse(2, "is for PostgreSQL dumps", "backup", "--seal", out)
	c.env["DASHBOARD_LOG_LEVEL"] = "loud"
	refuse(2, "DASHBOARD_LOG_LEVEL", "backup", "--out", out)
	var stdout, stderr bytes.Buffer
	if code := subcommand([]string{"version", "--json"}, &stdout, &stderr); code != 0 || !json.Valid(stdout.Bytes()) {
		t.Errorf("version --json = %d %q %s", code, stdout.String(), stderr.String())
	}
}
