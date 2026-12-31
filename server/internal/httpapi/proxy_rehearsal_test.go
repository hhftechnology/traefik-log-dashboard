//go:build testauth

package httpapi_test

// Rehearsals of the dashboard behind reverse proxies (T09.8, #147, D#152,
// D#145): a Basic Auth proxy, a Pangolin-style proxy that checks access
// token headers and forwards the user it signed in, and a proxy that serves
// the dashboard under a subpath. Each runs the real agent binary, signs in
// the way a browser does, calls the API with an API token in the
// X-TLD-Token header, opens the log stream and reconnects it, then checks
// what reached the agent and the logs. Synthetic credentials only.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/agentclient"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/streamcheck"
)

// Synthetic proxy credentials.
const (
	proxyUser        = "synthetic-proxy-user"
	proxyPass        = "synthetic-proxy-pass-0001"
	pangolinTokenID  = "idididididid"
	pangolinToken    = "tokentokentoken"
	rehearsalAgentID = "agent-1"
)

// headerLog keeps the headers of every request that reached the agent.
type headerLog struct {
	mu   sync.Mutex
	seen []http.Header
}

func (l *headerLog) add(h http.Header) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.seen = append(l.seen, h.Clone())
}

func (l *headerLog) all() []http.Header {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.seen)
}

// rehearsal is one proxy, a dashboard behind it and a real agent.
type rehearsal struct {
	x       *site
	dash    *httptest.Server
	front   *httptest.Server
	logPath string
	agent   *headerLog
	base    string // the base path the browser uses
}

type rehearsalOptions struct {
	basePath      string
	forwardedUser string
	// gate decides whether the front proxy lets a request through, and
	// may change it on the way (add a header).
	gate func(r *http.Request) bool
}

// newRehearsal starts the agent, a header-recording hop in front of it, the
// dashboard (trusting the loopback proxy) and the front proxy.
func newRehearsal(t *testing.T, o rehearsalOptions) *rehearsal {
	t.Helper()
	if testing.Short() {
		t.Skip("builds and runs the agent")
	}
	dir := t.TempDir()
	logPath := filepath.Join(dir, "access.log")
	if err := os.WriteFile(logPath, []byte(streamcheck.AccessLines(1, 5)), 0o600); err != nil {
		t.Fatal(err)
	}
	agentSecret := "synthetic-agent-secret-0001"
	agentURL := startAgent(t, dir, logPath, agentSecret)

	// A recording hop between the dashboard and the agent: the agent side
	// of the boundary.
	hl := &headerLog{}
	au, _ := url.Parse(agentURL)
	art := &http.Transport{}
	arp := httputil.NewSingleHostReverseProxy(au)
	arp.FlushInterval = -1
	arp.Transport = art
	hop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hl.add(r.Header)
		arp.ServeHTTP(w, r)
	}))
	t.Cleanup(func() { hop.CloseClientConnections(); hop.Close(); art.CloseIdleConnections() })

	client, err := agentclient.New(hop.URL, agentSecret, agentclient.Options{ConnectTimeout: 2 * time.Second, IdleTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.CloseIdleConnections)
	x := newSite(t, siteOptions{basePath: o.basePath, trusted: "127.0.0.1/32,::1/128", forwardedUser: o.forwardedUser, agent: client})
	dash := httptest.NewServer(x.api)
	t.Cleanup(func() { dash.CloseClientConnections(); dash.Close() })

	du, _ := url.Parse(dash.URL)
	drt := &http.Transport{}
	drp := httputil.NewSingleHostReverseProxy(du)
	drp.FlushInterval = -1
	drp.Transport = drt
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !o.gate(r) {
			w.Header().Set("WWW-Authenticate", `Basic realm="proxy"`)
			http.Error(w, "proxy: unauthorized", http.StatusUnauthorized)
			return
		}
		// TLS ends at the proxy, as with Traefik's websecure entry point.
		r.Header.Set("X-Forwarded-Proto", "https")
		drp.ServeHTTP(w, r)
	}))
	t.Cleanup(func() { front.CloseClientConnections(); front.Close(); drt.CloseIdleConnections() })
	return &rehearsal{x: x, dash: dash, front: front, logPath: logPath, agent: hl, base: o.basePath}
}

// call sends one request through the front proxy.
func (rh *rehearsal) call(t *testing.T, method, path string, body any, h http.Header) (*http.Response, []byte) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = strings.NewReader(string(b))
	}
	req, err := http.NewRequestWithContext(t.Context(), method, rh.front.URL+rh.base+path, rd)
	if err != nil {
		t.Fatal(err)
	}
	maps.Copy(req.Header, h)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	return resp, b
}

// browser adds the header a browser sends with a same-origin request.
func browser(extra http.Header) http.Header {
	return withHeaders(http.Header{"Sec-Fetch-Site": {"same-origin"}}, extra)
}

func basicHeader(user, pass string) http.Header {
	return http.Header{"Authorization": {"Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass))}}
}

func withHeaders(hs ...http.Header) http.Header {
	out := http.Header{}
	for _, h := range hs {
		for k, v := range h {
			out[k] = append(out[k], v...)
		}
	}
	return out
}

// signInThrough signs in through the proxy and returns the session cookie
// as a Cookie header value, checking its attributes.
func (rh *rehearsal) signInThrough(t *testing.T, proxyCreds http.Header) string {
	t.Helper()
	resp, body := rh.call(t, http.MethodPost, "/api/v1/sessions",
		map[string]string{"username": adminName, "password": adminPassword}, browser(proxyCreds))
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("sign-in through the proxy = %d %s", resp.StatusCode, body)
	}
	cookies := resp.Cookies()
	if len(cookies) != 1 {
		t.Fatalf("sign-in set %d cookies", len(cookies))
	}
	c := cookies[0]
	wantPath := "/"
	if rh.base != "" {
		wantPath = rh.base
	}
	if c.Path != wantPath || !c.Secure || !c.HttpOnly {
		t.Fatalf("session cookie path %q secure %v httponly %v, want path %q, Secure and HttpOnly", c.Path, c.Secure, c.HttpOnly, wantPath)
	}
	return c.Name + "=" + c.Value
}

// tokenThrough creates an API token through the proxy with the session.
func (rh *rehearsal) tokenThrough(t *testing.T, proxyCreds http.Header, cookie string) string {
	t.Helper()
	resp, body := rh.call(t, http.MethodPost, "/api/v1/me/tokens",
		map[string]any{"name": "synthetic-proxy-rehearsal", "scopes": []string{"logs:read", "users:read"}},
		browser(withHeaders(proxyCreds, http.Header{"Cookie": {cookie}})))
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create token through the proxy = %d %s", resp.StatusCode, body)
	}
	var out struct{ Token string }
	if err := json.Unmarshal(body, &out); err != nil || out.Token == "" {
		t.Fatalf("token body %s", body)
	}
	return out.Token
}

// sse is an open dashboard log stream.
type sse struct {
	cancel context.CancelFunc
	frames chan agentclient.Frame
	done   chan struct{}
	once   sync.Once
}

// openStream opens the log stream through the proxy and waits for its
// opening comment.
func (rh *rehearsal) openStream(t *testing.T, h http.Header) *sse {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, rh.front.URL+rh.base+streamPath(rehearsalAgentID), nil)
	maps.Copy(req.Header, h)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		cancel()
		t.Fatalf("stream through the proxy = %d %s", resp.StatusCode, b)
	}
	s := &sse{cancel: cancel, frames: make(chan agentclient.Frame, 256), done: make(chan struct{})}
	dec := agentclient.NewDecoder(resp.Body, 0, 0)
	dec.KeepComments = true
	go func() {
		defer close(s.done)
		defer func() { _ = resp.Body.Close() }()
		for {
			f, err := dec.Next()
			if err != nil {
				return
			}
			select {
			case s.frames <- f:
			case <-ctx.Done():
				return
			}
		}
	}()
	t.Cleanup(s.close)
	s.next(t, func(f agentclient.Frame) bool { return f.IsComment() && f.Comment == "stream opened" })
	return s
}

func (s *sse) next(t *testing.T, match func(agentclient.Frame) bool) agentclient.Frame {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case f := <-s.frames:
			if match(f) {
				return f
			}
		case <-s.done:
			t.Fatal("the stream ended")
		case <-deadline:
			t.Fatal("no matching frame within 10s")
		}
	}
}

func (s *sse) close() {
	s.once.Do(func() {
		s.cancel()
		<-s.done
	})
}

func isLog(n int) func(agentclient.Frame) bool {
	return func(f agentclient.Frame) bool {
		if f.Event != "log" {
			return false
		}
		var ev logEvent
		return json.Unmarshal([]byte(f.Data), &ev) == nil && ev.Record.RequestPath != nil && *ev.Record.RequestPath == streamcheck.RequestPath(n)
	}
}

// streamAndReconnect opens the stream, reads a new record, drops the
// connection and reconnects with the last event ID, then reads the next.
func (rh *rehearsal) streamAndReconnect(t *testing.T, h http.Header, first int) {
	t.Helper()
	s := rh.openStream(t, h)
	appendLines(t, rh.logPath, first, first)
	f := s.next(t, isLog(first))
	s.close()
	if !f.HasID || f.ID == "" {
		t.Fatal("log event without an id to resume from")
	}
	appendLines(t, rh.logPath, first+1, first+1)
	s = rh.openStream(t, withHeaders(h, http.Header{"Last-Event-Id": {f.ID}}))
	s.next(t, isLog(first+1))
	s.close()
}

// allowedAgentHeaders is the exact set of headers the agent may receive:
// the dashboard's allowlist and the transport's Accept-Encoding. The hop
// records them before it adds anything of its own.
var allowedAgentHeaders = []string{"Accept", "Accept-Encoding", "Last-Event-Id", "User-Agent", "X-Agent-Token", "X-Request-Id"}

// checkAgentSide asserts every request that reached the agent carried only
// allowed headers and none of the client's credentials
// (TestProxyStripsClientCredentials, end to end).
func (rh *rehearsal) checkAgentSide(t *testing.T, secrets ...string) {
	t.Helper()
	seen := rh.agent.all()
	if len(seen) == 0 {
		t.Fatal("no request reached the agent")
	}
	for i, h := range seen {
		for k := range h {
			if !slices.Contains(allowedAgentHeaders, k) {
				t.Errorf("agent request %d carried %s", i, k)
			}
		}
		if h.Get("X-Agent-Token") == "" {
			t.Errorf("agent request %d had no agent credential", i)
		}
		for _, v := range h {
			for _, s := range secrets {
				if strings.Contains(strings.Join(v, " "), s) {
					t.Errorf("agent request %d carried a client credential", i)
				}
			}
		}
	}
}

// checkLogs stops the dashboard and asserts no secret reached its log
// (TestProxyCredentialsNeverLogged, end to end).
func (rh *rehearsal) checkLogs(t *testing.T, secrets ...string) {
	t.Helper()
	rh.front.CloseClientConnections()
	rh.dash.CloseClientConnections()
	rh.dash.Close()
	logs := rh.x.logs.String()
	if !strings.Contains(logs, `"msg":"request"`) {
		t.Fatal("the log has no request record")
	}
	for _, s := range secrets {
		if strings.Contains(logs, s) {
			t.Errorf("the dashboard log holds a credential (%d characters)", len(s))
		}
	}
}

func cookieValue(c string) string {
	_, v, _ := strings.Cut(c, "=")
	return v
}

func tokenSecret(tok string) string {
	_, secret, _ := strings.Cut(strings.TrimPrefix(tok, "tld_"), "_")
	return secret
}

// TestBasicAuthProxyFlow: a Basic Auth proxy in front of the dashboard
// passes Authorization: Basic through (Traefik's basicAuth does unless
// removeHeader is set). The Basic credential is never an app identity:
// sign-in sets a cookie, the API token goes in X-TLD-Token, and the stream
// reconnects (#147).
func TestBasicAuthProxyFlow(t *testing.T) {
	rh := newRehearsal(t, rehearsalOptions{gate: func(r *http.Request) bool {
		u, p, ok := r.BasicAuth()
		return ok && u == proxyUser && p == proxyPass
	}})
	basic := basicHeader(proxyUser, proxyPass)

	if resp, _ := rh.call(t, http.MethodGet, "/api/v1/users", nil, basic); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("Basic only = %d, want 401: the proxy credential is not an app identity", resp.StatusCode)
	}
	if resp, _ := rh.call(t, http.MethodGet, "/api/v1/users", nil, nil); resp.StatusCode != http.StatusUnauthorized || resp.Header.Get("WWW-Authenticate") != `Basic realm="proxy"` {
		t.Fatalf("no proxy credential = %d: the proxy must refuse", resp.StatusCode)
	}
	cookie := rh.signInThrough(t, basic)
	if resp, body := rh.call(t, http.MethodGet, "/api/v1/sessions/current", nil, browser(withHeaders(basic, http.Header{"Cookie": {cookie}}))); resp.StatusCode != http.StatusOK {
		t.Fatalf("current session through the proxy = %d %s", resp.StatusCode, body)
	}
	tok := rh.tokenThrough(t, basic, cookie)
	tokHeader := http.Header{"X-Tld-Token": {tok}}
	if resp, body := rh.call(t, http.MethodGet, "/api/v1/users", nil, withHeaders(basic, tokHeader)); resp.StatusCode != http.StatusOK {
		t.Fatalf("token in X-TLD-Token behind Basic = %d %s", resp.StatusCode, body)
	}
	rh.streamAndReconnect(t, withHeaders(basic, tokHeader), 6)
	rh.streamAndReconnect(t, browser(withHeaders(basic, http.Header{"Cookie": {cookie}})), 8)

	secrets := []string{proxyPass, base64.StdEncoding.EncodeToString([]byte(proxyUser + ":" + proxyPass)), tokenSecret(tok), cookieValue(cookie), adminPassword}
	rh.checkAgentSide(t, secrets...)
	rh.checkLogs(t, secrets...)
}

// TestPangolinProxyFlow: a Pangolin-style proxy checks P-Access-Token-Id and
// P-Access-Token (or the p_token query), passes them through, and names the
// user it signed in with Remote-User (D#152). Header names from
// https://docs.pangolin.net/manage/access-control/links and
// https://docs.pangolin.net/manage/access-control/forwarded-headers.
func TestPangolinProxyFlow(t *testing.T) {
	rh := newRehearsal(t, rehearsalOptions{forwardedUser: "Remote-User", gate: func(r *http.Request) bool {
		ok := r.Header.Get("P-Access-Token-Id") == pangolinTokenID && r.Header.Get("P-Access-Token") == pangolinToken
		ok = ok || r.URL.Query().Get("p_token") == pangolinTokenID+"."+pangolinToken
		if ok {
			// Pangolin names the user its own sign-in found.
			r.Header.Set("Remote-User", adminName)
		}
		return ok
	}})
	pangolin := http.Header{"P-Access-Token-Id": {pangolinTokenID}, "P-Access-Token": {pangolinToken}}

	// The forwarded user is the identity; the access token is not.
	if resp, body := rh.call(t, http.MethodGet, "/api/v1/users", nil, pangolin); resp.StatusCode != http.StatusOK {
		t.Fatalf("Pangolin-signed request with Remote-User = %d %s", resp.StatusCode, body)
	}
	// Session-only operations stay closed to a forwarded user.
	if resp, _ := rh.call(t, http.MethodGet, "/api/v1/me/tokens", nil, browser(pangolin)); resp.StatusCode == http.StatusOK {
		t.Fatal("a forwarded user listed API tokens: token management needs a session")
	}
	if resp, _ := rh.call(t, http.MethodGet, "/api/v1/users?p_token="+url.QueryEscape(pangolinTokenID+"."+pangolinToken), nil, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("p_token query = %d", resp.StatusCode)
	}
	// Browser sign-in and tokens still work behind Pangolin.
	cookie := rh.signInThrough(t, pangolin)
	tok := rh.tokenThrough(t, pangolin, cookie)
	if resp, body := rh.call(t, http.MethodGet, "/api/v1/users", nil, withHeaders(pangolin, http.Header{"X-Tld-Token": {tok}})); resp.StatusCode != http.StatusOK {
		t.Fatalf("token behind Pangolin = %d %s", resp.StatusCode, body)
	}
	rh.streamAndReconnect(t, withHeaders(pangolin, http.Header{"X-Tld-Token": {tok}}), 6)
	rh.streamAndReconnect(t, pangolin, 8) // as the forwarded user

	secrets := []string{pangolinToken, pangolinTokenID, tokenSecret(tok), cookieValue(cookie), adminPassword}
	rh.checkAgentSide(t, secrets...)
	for i, h := range rh.agent.all() {
		if h.Get("Remote-User") != "" {
			t.Errorf("agent request %d carried Remote-User", i)
		}
	}
	rh.checkLogs(t, secrets...)
}

// TestSubpathBehindProxy serves the dashboard under /logs behind a proxy
// that passes the prefix through (D#145): sign-in, cookie path, token,
// stream and reconnect all work under the subpath.
func TestSubpathBehindProxy(t *testing.T) {
	rh := newRehearsal(t, rehearsalOptions{basePath: "/logs", gate: func(r *http.Request) bool {
		return strings.HasPrefix(r.URL.Path, "/logs/")
	}})
	cookie := rh.signInThrough(t, nil)
	if resp, body := rh.call(t, http.MethodGet, "/api/v1/users", nil, browser(http.Header{"Cookie": {cookie}})); resp.StatusCode != http.StatusOK {
		t.Fatalf("users under /logs = %d %s", resp.StatusCode, body)
	}
	tok := rh.tokenThrough(t, nil, cookie)
	rh.streamAndReconnect(t, http.Header{"Authorization": {"Bearer " + tok}}, 6)
	rh.streamAndReconnect(t, http.Header{"X-Tld-Token": {tok}}, 8)
	rh.checkAgentSide(t, tokenSecret(tok), cookieValue(cookie))
	rh.checkLogs(t, tokenSecret(tok), cookieValue(cookie), adminPassword)
}
