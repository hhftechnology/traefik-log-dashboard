package identity_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite" // read the users table directly

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/identity"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/logging"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/statedir"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/sqlite"
)

// Synthetic credentials: test fixtures, not real secrets.
const (
	adminPassword = "synthetic-password-0001"
	wideOpen      = 1 << 20
)

// install is a v4 state directory with its store, setup and API.
type install struct {
	dataDir string
	state   *statedir.State
	store   *sqlite.Store
	setup   *identity.Setup
	api     http.Handler
	logs    *bytes.Buffer
}

type installOptions struct {
	dataDir   string // "" means a new temporary directory
	tokenFile string
	limits    identity.Limit
	logs      *bytes.Buffer
}

// newInstall opens the state directory and store the way the dashboard
// does, then builds setup and the API on them.
func newInstall(t *testing.T, o installOptions) *install {
	t.Helper()
	ctx := context.Background()
	if o.dataDir == "" {
		o.dataDir = t.TempDir()
	}
	if o.logs == nil {
		o.logs = &bytes.Buffer{}
	}
	if o.limits.Burst == 0 {
		o.limits = identity.Limit{Burst: wideOpen, Every: time.Millisecond}
	}
	log := logging.New(o.logs, slog.LevelDebug)
	st, err := statedir.Open(ctx, statedir.Options{
		Dir:        filepath.Join(o.dataDir, "v4", "dashboard"),
		LegacyRoot: o.dataDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	s, err := sqlite.Open(ctx, sqlite.Options{Dir: st.Dir, InstallID: st.Marker.InstallID})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	svc, err := identity.NewSetup(ctx, identity.SetupOptions{
		StateDir:    st.Dir,
		TokenFile:   o.tokenFile,
		Store:       s.Setup(),
		Logger:      log,
		ClientLimit: o.limits,
		GlobalLimit: o.limits,
	})
	if err != nil {
		t.Fatal(err)
	}
	api := httpapi.NewHandler(httpapi.Options{
		Logger:       log,
		MaxBodyBytes: 1 << 20,
		Setup:        svc,
		Stream:       openStream{},
	})
	return &install{dataDir: o.dataDir, state: st, store: s, setup: svc, api: api, logs: o.logs}
}

// reopen closes the store and starts again on the same directory, as a
// restart of the process does.
func (in *install) reopen(t *testing.T) *install {
	t.Helper()
	if err := in.store.Close(); err != nil {
		t.Fatal(err)
	}
	return newInstall(t, installOptions{dataDir: in.dataDir, logs: in.logs})
}

func (in *install) tokenPath() string { return filepath.Join(in.state.Dir, identity.TokenFileName) }

func (in *install) token(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(in.tokenPath())
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

// users counts the rows of the users table, read from the database file.
func (in *install) users(t *testing.T) int {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(in.state.Dir, sqlite.FileName)+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// openStream would serve the log stream; the gate must keep it closed.
type openStream struct{}

func (openStream) StreamAgentLogs(w http.ResponseWriter, _ *http.Request, _ gen.AgentIdPath, _ gen.StreamAgentLogsParams) {
	w.WriteHeader(http.StatusOK)
}

func (in *install) do(t *testing.T, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var b []byte
	if body != nil {
		var err error
		if b, err = json.Marshal(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Cookie", "tld_session=synthetic-session-0001")
	w := httptest.NewRecorder()
	in.api.ServeHTTP(w, req)
	return w
}

func setupBody(token, username string) map[string]string {
	return map[string]string{"setupToken": token, "username": username, "password": adminPassword}
}

func errorCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var e gen.Error
	if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil {
		t.Fatalf("body is not an Error: %s", w.Body)
	}
	return e.Error
}

// recordingMux collects the routes the generated server registers: one
// per operation of the contract.
type recordingMux struct{ patterns []string }

func (m *recordingMux) HandleFunc(pattern string, _ func(http.ResponseWriter, *http.Request)) {
	m.patterns = append(m.patterns, pattern)
}

func (m *recordingMux) ServeHTTP(http.ResponseWriter, *http.Request) {}

func operations(t *testing.T) []string {
	t.Helper()
	var rec recordingMux
	gen.HandlerWithOptions(gen.NewStrictHandler(nil, nil), gen.StdHTTPServerOptions{BaseRouter: &rec, BaseURL: httpapi.BaseURL})
	slices.Sort(rec.patterns)
	if len(rec.patterns) < 60 {
		t.Fatalf("only %d operations registered", len(rec.patterns))
	}
	return rec.patterns
}

// openBeforeSetup is written out here, apart from the server's own list,
// so a route opened by mistake fails this test.
var openBeforeSetup = []string{
	"GET /api/v1/health/live",
	"GET /api/v1/health/ready",
	"GET /api/v1/settings/client",
	"GET /api/v1/setup",
	"GET /api/v1/version",
	"POST /api/v1/setup",
}

var pathParam = regexp.MustCompile(`\{[^}]+\}`)

func request(pattern string) (method, path string) {
	method, path, _ = strings.Cut(pattern, " ")
	return method, pathParam.ReplaceAllString(path, "x_1")
}

func TestProtectedRoutesUnavailableBeforeSetup(t *testing.T) {
	in := newInstall(t, installOptions{})
	ops := operations(t)
	gated := 0
	for _, pattern := range ops {
		method, path := request(pattern)
		w := in.do(t, method, path, map[string]any{})
		if slices.Contains(openBeforeSetup, pattern) {
			if w.Code == http.StatusForbidden {
				t.Errorf("%s is open before setup but answered 403", pattern)
			}
			continue
		}
		gated++
		if w.Code != http.StatusForbidden || errorCode(t, w) != "setup_required" {
			t.Errorf("%s answered %d %s, want 403 setup_required", pattern, w.Code, w.Body)
		}
	}
	if want := len(ops) - len(openBeforeSetup); gated != want {
		t.Errorf("%d operations gated, want %d", gated, want)
	}
	t.Logf("checked %d operations: %d answer setup_required; open before setup: %v", len(ops), gated, openBeforeSetup)

	if w := in.do(t, http.MethodPost, "/api/v1/setup", setupBody(in.token(t), "admin")); w.Code != http.StatusCreated {
		t.Fatalf("setup = %d %s", w.Code, w.Body)
	}
	for _, pattern := range ops {
		method, path := request(pattern)
		if w := in.do(t, method, path, map[string]any{}); w.Code == http.StatusForbidden && errorCode(t, w) == "setup_required" {
			t.Errorf("%s still answers setup_required after setup", pattern)
		}
	}
}

func TestConcurrentFirstAdminOneWins(t *testing.T) {
	in := newInstall(t, installOptions{})
	token := in.token(t)
	const n = 50
	codes := make([]int, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range n {
		wg.Go(func() {
			<-start
			codes[i] = in.do(t, http.MethodPost, "/api/v1/setup", setupBody(token, fmt.Sprintf("admin-%02d", i))).Code
		})
	}
	close(start)
	wg.Wait()
	created, conflicts := 0, 0
	for _, c := range codes {
		switch c {
		case http.StatusCreated:
			created++
		case http.StatusConflict:
			conflicts++
		default:
			t.Errorf("unexpected status %d", c)
		}
	}
	if created != 1 || conflicts != n-1 {
		t.Fatalf("created %d, conflicts %d; want 1 and %d", created, conflicts, n-1)
	}
	if got := in.users(t); got != 1 {
		t.Fatalf("store holds %d users, want 1", got)
	}
}

func TestSetupSecretSingleUse(t *testing.T) {
	in := newInstall(t, installOptions{})
	fi, err := os.Stat(in.tokenPath())
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("setup-token mode = %o, want 600", fi.Mode().Perm())
	}
	token := in.token(t)
	if len(token) != 43 {
		t.Fatalf("token has %d characters, want 43 (32 bytes, base64url)", len(token))
	}
	var status gen.SetupStatus
	w := in.do(t, http.MethodGet, "/api/v1/setup", nil)
	if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil || !status.Required {
		t.Fatalf("GET /setup = %d %s, want required", w.Code, w.Body)
	}

	w = in.do(t, http.MethodPost, "/api/v1/setup", setupBody(token, "admin"))
	if w.Code != http.StatusCreated {
		t.Fatalf("setup = %d %s", w.Code, w.Body)
	}
	var res gen.SetupResult
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil || res.Username != "admin" || res.Role != "admin" || res.UserId == "" {
		t.Fatalf("result = %s", w.Body)
	}
	if strings.Contains(w.Body.String(), adminPassword) {
		t.Fatal("the answer holds the password")
	}
	if _, err := os.Stat(in.tokenPath()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("setup-token still exists after setup: %v", err)
	}
	w = in.do(t, http.MethodPost, "/api/v1/setup", setupBody(token, "second"))
	if w.Code != http.StatusConflict || errorCode(t, w) != "setup_completed" {
		t.Fatalf("second setup = %d %s, want 409 setup_completed", w.Code, w.Body)
	}
	w = in.do(t, http.MethodGet, "/api/v1/setup", nil)
	if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil || status.Required {
		t.Fatalf("GET /setup after setup = %s, want not required", w.Body)
	}
	if got := in.users(t); got != 1 {
		t.Fatalf("store holds %d users, want 1", got)
	}
}

func TestSetupRejectsWrongSecretConstantTime(t *testing.T) {
	in := newInstall(t, installOptions{})
	token := in.token(t)
	flipped := "A"
	if strings.HasSuffix(token, "A") {
		flipped = "B"
	}
	// The check compares fixed-size digests, so none of these returns
	// early: a prefix, a longer value and a different length take the same
	// path as a value that differs only in its last character.
	for name, wrong := range map[string]string{
		"prefix":        token[:len(token)-1],
		"longer":        token + "A",
		"last differs":  token[:len(token)-1] + flipped,
		"short":         "x",
		"other length":  strings.Repeat("y", 200),
		"padded":        " " + token,
		"digest of it":  fmt.Sprintf("%x", sha256.Sum256([]byte(token))),
		"another token": strings.Repeat("A", len(token)),
	} {
		w := in.do(t, http.MethodPost, "/api/v1/setup", setupBody(wrong, "admin"))
		if w.Code != http.StatusUnauthorized || errorCode(t, w) != "unauthorized" {
			t.Errorf("%s: %d %s, want 401 unauthorized", name, w.Code, w.Body)
		}
	}
	if w := in.do(t, http.MethodPost, "/api/v1/setup", map[string]string{"username": "admin", "password": adminPassword}); w.Code != http.StatusBadRequest {
		t.Errorf("missing token: %d, want 400", w.Code)
	}
	if req, err := in.setup.Required(context.Background()); err != nil || !req {
		t.Fatalf("a wrong token changed setup state: required=%v err=%v", req, err)
	}
	if got := in.users(t); got != 0 {
		t.Fatalf("wrong tokens created %d users", got)
	}
	// A token in the query string is never read.
	w := in.do(t, http.MethodPost, "/api/v1/setup?setupToken="+token, map[string]string{"username": "admin", "password": adminPassword})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("token in the query: %d %s, want 400", w.Code, w.Body)
	}
}

func TestSetupValidatesInput(t *testing.T) {
	in := newInstall(t, installOptions{})
	token := in.token(t)
	for name, body := range map[string]map[string]string{
		"short password": {"setupToken": token, "username": "admin", "password": "short"},
		"blank username": {"setupToken": token, "username": " ", "password": adminPassword},
	} {
		if w := in.do(t, http.MethodPost, "/api/v1/setup", body); w.Code != http.StatusBadRequest || errorCode(t, w) != "validation_failed" {
			t.Errorf("%s: %d %s, want 400 validation_failed", name, w.Code, w.Body)
		}
	}
	if w := in.do(t, http.MethodPost, "/api/v1/setup", map[string]any{"setupToken": token, "username": "a", "password": adminPassword, "role": "viewer"}); w.Code != http.StatusBadRequest {
		t.Errorf("unknown field: %d, want 400", w.Code)
	}
	if got := in.users(t); got != 0 {
		t.Fatalf("invalid input created %d users", got)
	}
}

func TestSetupRateLimited(t *testing.T) {
	in := newInstall(t, installOptions{limits: identity.Limit{Burst: 2, Every: time.Hour}})
	for i := range 2 {
		if w := in.do(t, http.MethodPost, "/api/v1/setup", setupBody("wrong-synthetic-token", "admin")); w.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: %d, want 401", i+1, w.Code)
		}
	}
	w := in.do(t, http.MethodPost, "/api/v1/setup", setupBody(in.token(t), "admin"))
	if w.Code != http.StatusTooManyRequests || errorCode(t, w) != "rate_limited" || w.Header().Get("Retry-After") == "" {
		t.Fatalf("third attempt: %d %s Retry-After=%q, want 429 rate_limited", w.Code, w.Body, w.Header().Get("Retry-After"))
	}
}

func TestSetupSurvivesRestart(t *testing.T) {
	in := newInstall(t, installOptions{})
	first := in.token(t)

	// A restart before setup reuses the token file.
	in = in.reopen(t)
	if got := in.token(t); got != first {
		t.Fatal("restart before setup replaced the token")
	}
	// A restart with the file gone generates a new token; the old one no
	// longer works.
	if err := os.Remove(in.tokenPath()); err != nil {
		t.Fatal(err)
	}
	in = in.reopen(t)
	second := in.token(t)
	if second == first {
		t.Fatal("new token equals the removed one")
	}
	if w := in.do(t, http.MethodPost, "/api/v1/setup", setupBody(first, "admin")); w.Code != http.StatusUnauthorized {
		t.Fatalf("old token: %d, want 401", w.Code)
	}
	if w := in.do(t, http.MethodPost, "/api/v1/setup", setupBody(second, "admin")); w.Code != http.StatusCreated {
		t.Fatalf("setup = %d %s", w.Code, w.Body)
	}

	// After setup a restart generates nothing, removes a leftover file and
	// keeps the gate open.
	if err := os.WriteFile(in.tokenPath(), []byte(second+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	in = in.reopen(t)
	if _, err := os.Stat(in.tokenPath()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("setup-token exists after a restart past setup: %v", err)
	}
	if w := in.do(t, http.MethodPost, "/api/v1/setup", setupBody(second, "again")); w.Code != http.StatusConflict {
		t.Fatalf("setup after restart = %d, want 409", w.Code)
	}
	if w := in.do(t, http.MethodGet, "/api/v1/agents", nil); w.Code == http.StatusForbidden {
		t.Fatalf("GET /agents after restart = %d %s, want past the gate", w.Code, w.Body)
	}
	if got := in.users(t); got != 1 {
		t.Fatalf("store holds %d users, want 1", got)
	}
}

func TestSetupOnHostWithV3Data(t *testing.T) {
	data := t.TempDir()
	v3 := map[string][]byte{}
	for _, name := range []string{"dashboard.db", "dashboard.db-wal", "dashboard.db-shm"} {
		b := []byte("synthetic v3 file " + name)
		if err := os.WriteFile(filepath.Join(data, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
		v3[name] = b
	}
	in := newInstall(t, installOptions{dataDir: data})
	if !in.state.LegacyDetected() {
		t.Fatal("v3 data not detected")
	}
	if filepath.Dir(in.tokenPath()) != in.state.Dir || in.state.Dir == data {
		t.Fatalf("token file %s is not in the v4 state directory", in.tokenPath())
	}
	if w := in.do(t, http.MethodGet, "/api/v1/agents", nil); w.Code != http.StatusForbidden {
		t.Fatalf("protected route beside v3 data = %d, want 403", w.Code)
	}
	if w := in.do(t, http.MethodPost, "/api/v1/setup", setupBody(in.token(t), "admin")); w.Code != http.StatusCreated {
		t.Fatalf("setup = %d %s", w.Code, w.Body)
	}
	for name, want := range v3 {
		got, err := os.ReadFile(filepath.Join(data, name))
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("v3 file %s changed: %v", name, err)
		}
	}
}

func TestSetupTokenNeverLogged(t *testing.T) {
	var logs bytes.Buffer
	in := newInstall(t, installOptions{logs: &logs})
	token := in.token(t)
	in.do(t, http.MethodPost, "/api/v1/setup", setupBody(token+"x", "admin"))
	in.do(t, http.MethodPost, "/api/v1/setup?setupToken="+token, setupBody(token, "admin"))
	in.do(t, http.MethodPost, "/api/v1/setup", setupBody(token, "admin2"))
	in = in.reopen(t)
	out := logs.String()
	if strings.Contains(out, token) {
		t.Fatalf("the setup token reached the log:\n%s", out)
	}
	if strings.Contains(out, adminPassword) {
		t.Fatal("the password reached the log")
	}
	if !strings.Contains(out, in.tokenPath()) {
		t.Fatalf("the log does not name the token file:\n%s", out)
	}
	if !strings.Contains(out, "first administrator created") {
		t.Fatalf("setup completion not logged:\n%s", out)
	}
}

func TestSetupOperatorTokenFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "operator-token")
	token := "synthetic-operator-setup-token-0123456789"
	if err := os.WriteFile(file, []byte(token+"\n"), 0o400); err != nil {
		t.Fatal(err)
	}
	in := newInstall(t, installOptions{tokenFile: file})
	if _, err := os.Stat(in.tokenPath()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a token was generated although the operator supplied one: %v", err)
	}
	if w := in.do(t, http.MethodPost, "/api/v1/setup", setupBody(token, "admin")); w.Code != http.StatusCreated {
		t.Fatalf("setup = %d %s", w.Code, w.Body)
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("the operator's file was removed: %v", err)
	}

	short := filepath.Join(t.TempDir(), "short")
	if err := os.WriteFile(short, []byte("too-short"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	st, err := statedir.Open(ctx, statedir.Options{Dir: filepath.Join(t.TempDir(), "v4", "dashboard")})
	if err != nil {
		t.Fatal(err)
	}
	s, err := sqlite.Open(ctx, sqlite.Options{Dir: st.Dir, InstallID: st.Marker.InstallID})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	for _, f := range []string{short, filepath.Join(t.TempDir(), "missing")} {
		if _, err := identity.NewSetup(ctx, identity.SetupOptions{StateDir: st.Dir, TokenFile: f, Store: s.Setup()}); !errors.Is(err, identity.ErrTokenFile) {
			t.Errorf("token file %s: %v, want ErrTokenFile", filepath.Base(f), err)
		}
	}
}
