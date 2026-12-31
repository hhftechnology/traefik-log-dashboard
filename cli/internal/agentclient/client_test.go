package agentclient

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const testToken = "synthetic-agent-token-7f3a"

// countingAgent answers every request with the status that answer returns
// and counts the requests it receives.
type countingAgent struct {
	*httptest.Server
	n atomic.Int32
}

func newCountingAgent(t *testing.T, answer func(n int32, w http.ResponseWriter, r *http.Request)) *countingAgent {
	t.Helper()
	a := &countingAgent{}
	a.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answer(a.n.Add(1), w, r)
	}))
	t.Cleanup(a.Close)
	return a
}

func testClient(t *testing.T, url string, mod func(*Options)) *Client {
	t.Helper()
	o := Options{
		BaseURL:        url,
		Token:          testToken,
		RequestTimeout: time.Second,
		BaseBackoff:    time.Millisecond,
		MaxBackoff:     5 * time.Millisecond,
	}
	if mod != nil {
		mod(&o)
	}
	c, err := New(o)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c
}

// TestRevokedTokenStopsPolling: one 401, then no request at all for the
// next ten polls, each of which reports ErrCredentialRejected.
func TestRevokedTokenStopsPolling(t *testing.T) {
	agent := newCountingAgent(t, func(_ int32, w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "unauthorized: invalid token", http.StatusUnauthorized)
	})
	c := testClient(t, agent.URL, nil)

	trace := []string{}
	for tick := 0; tick <= 10; tick++ {
		_, err := c.Get(context.Background(), "/api/v1/logs/access", nil)
		if !errors.Is(err, ErrCredentialRejected) {
			t.Fatalf("tick %d: error %v, want ErrCredentialRejected", tick, err)
		}
		trace = append(trace, strconv.Itoa(int(agent.n.Load())))
	}
	if got := agent.n.Load(); got != 1 {
		t.Errorf("agent saw %d requests over 11 polls, want 1", got)
	}
	if !c.Rejected() {
		t.Error("Rejected() = false after a 401")
	}
	t.Logf("requests seen after each poll: %s", strings.Join(trace, " "))
}

// TestRequestDeadline: a stalled agent request returns within the request
// timeout plus 100 ms, and a timeout is not retried.
func TestRequestDeadline(t *testing.T) {
	release := make(chan struct{})
	agent := newCountingAgent(t, func(_ int32, w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	defer close(release)
	const timeout = 200 * time.Millisecond
	c := testClient(t, agent.URL, func(o *Options) { o.RequestTimeout = timeout })

	start := time.Now()
	_, err := c.Get(context.Background(), "/api/v1/logs/access", nil)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("stalled request returned no error")
	}
	if elapsed > timeout+100*time.Millisecond {
		t.Errorf("stalled request took %v, want at most %v", elapsed, timeout+100*time.Millisecond)
	}
	if !strings.Contains(err.Error(), "did not answer within") {
		t.Errorf("error %q does not say the agent timed out", err)
	}
	if got := agent.n.Load(); got != 1 {
		t.Errorf("timeout retried: %d requests", got)
	}
}

// TestRequestDeadlineCancelledByRoot: cancelling the caller's context ends
// the request at once.
func TestRequestDeadlineCancelledByRoot(t *testing.T) {
	agent := newCountingAgent(t, func(_ int32, _ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	c := testClient(t, agent.URL, func(o *Options) { o.RequestTimeout = 5 * time.Second })
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	start := time.Now()
	if _, err := c.Get(ctx, "/api/v1/logs/access", nil); !errors.Is(err, context.Canceled) {
		t.Errorf("error %v, want context.Canceled", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("cancel took %v", elapsed)
	}
}

// TestRetriesBounded: at most three attempts on 502, 503 and 504; none on
// 401, 403, 404 or any other 4xx.
func TestRetriesBounded(t *testing.T) {
	for _, tc := range []struct {
		status int
		want   int32
	}{
		{http.StatusServiceUnavailable, 3},
		{http.StatusBadGateway, 3},
		{http.StatusGatewayTimeout, 3},
		{http.StatusInternalServerError, 1},
		{http.StatusUnauthorized, 1},
		{http.StatusForbidden, 1},
		{http.StatusNotFound, 1},
		{http.StatusTooManyRequests, 1},
		{http.StatusBadRequest, 1},
	} {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			agent := newCountingAgent(t, func(_ int32, w http.ResponseWriter, _ *http.Request) {
				http.Error(w, "synthetic", tc.status)
			})
			c := testClient(t, agent.URL, nil)
			_, err := c.Get(context.Background(), "/api/v1/logs/access", nil)
			var se *StatusError
			switch {
			case tc.status == http.StatusUnauthorized:
				if !errors.Is(err, ErrCredentialRejected) {
					t.Fatalf("error %v, want ErrCredentialRejected", err)
				}
			case !errors.As(err, &se) || se.Code != tc.status:
				t.Fatalf("error %v, want a StatusError with %d", err, tc.status)
			}
			if got := agent.n.Load(); got != tc.want {
				t.Errorf("%d attempts, want %d", got, tc.want)
			}
		})
	}

	t.Run("recovers on the second attempt", func(t *testing.T) {
		agent := newCountingAgent(t, func(n int32, w http.ResponseWriter, _ *http.Request) {
			if n == 1 {
				http.Error(w, "busy", http.StatusServiceUnavailable)
				return
			}
			_, _ = io.WriteString(w, `{"logs":[]}`)
		})
		c := testClient(t, agent.URL, nil)
		body, err := c.Get(context.Background(), "/api/v1/logs/access", nil)
		if err != nil || string(body) != `{"logs":[]}` || agent.n.Load() != 2 {
			t.Errorf("body %q, error %v, %d attempts", body, err, agent.n.Load())
		}
	})

	t.Run("honors Retry-After", func(t *testing.T) {
		agent := newCountingAgent(t, func(n int32, w http.ResponseWriter, _ *http.Request) {
			if n == 1 {
				w.Header().Set("Retry-After", "1")
				http.Error(w, "busy", http.StatusServiceUnavailable)
				return
			}
			_, _ = io.WriteString(w, `{}`)
		})
		c := testClient(t, agent.URL, func(o *Options) { o.RequestTimeout = 3 * time.Second })
		start := time.Now()
		if _, err := c.Get(context.Background(), "/x", nil); err != nil {
			t.Fatal(err)
		}
		if elapsed := time.Since(start); elapsed < time.Second {
			t.Errorf("retried after %v, Retry-After asked for 1s", elapsed)
		}
	})

	t.Run("Retry-After beyond the cap is not waited for", func(t *testing.T) {
		agent := newCountingAgent(t, func(_ int32, w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Retry-After", "3600")
			http.Error(w, "busy", http.StatusServiceUnavailable)
		})
		c := testClient(t, agent.URL, nil)
		start := time.Now()
		_, err := c.Get(context.Background(), "/x", nil)
		if err == nil || agent.n.Load() != 1 || time.Since(start) > time.Second {
			t.Errorf("error %v after %d attempts in %v", err, agent.n.Load(), time.Since(start))
		}
	})

	t.Run("network errors", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		var accepted atomic.Int32
		go func() {
			for {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				accepted.Add(1)
				_ = conn.Close() // reset before any answer
			}
		}()
		defer func() { _ = ln.Close() }()
		c := testClient(t, "http://"+ln.Addr().String(), nil)
		if _, err := c.Get(context.Background(), "/x", nil); err == nil {
			t.Fatal("no error from a closed connection")
		}
		if got := accepted.Load(); got != 3 {
			t.Errorf("%d connections, want 3 attempts", got)
		}
	})
}

// TestAgentTokenHeader: the token goes in X-Agent-Token only; proxy
// credentials go in Authorization as Basic Auth and never mix with it.
func TestAgentTokenHeader(t *testing.T) {
	var got http.Header
	agent := newCountingAgent(t, func(_ int32, w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		_, _ = io.WriteString(w, `{}`)
	})

	c := testClient(t, agent.URL, nil)
	if _, err := c.Get(context.Background(), "/api/v1/logs/access", nil); err != nil {
		t.Fatal(err)
	}
	if got.Get(TokenHeader) != testToken || got.Get("Authorization") != "" {
		t.Errorf("headers %v: want the token in %s and no Authorization", got, TokenHeader)
	}

	c = testClient(t, agent.URL, func(o *Options) { o.ProxyUser, o.ProxyPassword = "proxy-user", "proxy-pass" })
	if _, err := c.Get(context.Background(), "/api/v1/logs/access", nil); err != nil {
		t.Fatal(err)
	}
	if got.Get(TokenHeader) != testToken {
		t.Errorf("%s = %q with a proxy in front", TokenHeader, got.Get(TokenHeader))
	}
	user, pass, ok := (&http.Request{Header: got}).BasicAuth()
	if !ok || user != "proxy-user" || pass != "proxy-pass" {
		t.Errorf("proxy Basic Auth = %q %q %v", user, pass, ok)
	}
	if strings.Contains(got.Get("Authorization"), testToken) {
		t.Error("agent token mixed into Authorization")
	}
}

// TestRedirectNotFollowed: a redirect would carry the token header to
// another address.
func TestRedirectNotFollowed(t *testing.T) {
	var elsewhere atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { elsewhere.Add(1) }))
	defer other.Close()
	agent := newCountingAgent(t, func(_ int32, w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/steal", http.StatusFound)
	})
	c := testClient(t, agent.URL, nil)
	if _, err := c.Get(context.Background(), "/x", nil); err == nil {
		t.Error("redirect gave no error")
	}
	if elsewhere.Load() != 0 {
		t.Error("redirect was followed")
	}
}

// TestClientErrorsRedactToken: an agent that echoes the token never gets it
// into an error string.
func TestClientErrorsRedactToken(t *testing.T) {
	agent := newCountingAgent(t, func(_ int32, w http.ResponseWriter, r *http.Request) {
		http.Error(w, "bad token "+r.Header.Get(TokenHeader)+" and "+r.Header.Get("Authorization"), http.StatusBadRequest)
	})
	c := testClient(t, agent.URL, func(o *Options) { o.ProxyUser, o.ProxyPassword = "u", "proxy-secret-pw" })
	_, err := c.Get(context.Background(), "/x", nil)
	if err == nil {
		t.Fatal("no error")
	}
	for _, secret := range []string{testToken, "proxy-secret-pw"} {
		if strings.Contains(err.Error(), secret) {
			t.Errorf("error %q holds a secret", err)
		}
	}
}

func TestNewRejectsBadURL(t *testing.T) {
	for _, u := range []string{"", "agent:5000", "ftp://agent", "http://"} {
		if _, err := New(Options{BaseURL: u}); err == nil {
			t.Errorf("New accepted %q", u)
		}
	}
}
