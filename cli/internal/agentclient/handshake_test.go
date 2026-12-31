package agentclient

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// v4Agent serves the liveness route and, when status is not empty, the
// authenticated status route with that body.
func v4Agent(t *testing.T, status string, statusCode int) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/health/live", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"status":"ok"}`)
	})
	if statusCode != 0 {
		mux.HandleFunc("GET /api/v1/status", func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get(TokenHeader) != testToken {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			w.WriteHeader(statusCode)
			_, _ = io.WriteString(w, status)
		})
	}
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

// TestHandshakeRejectsIncompatibleMajor: an agent on another API major is
// refused with one line that names both versions.
func TestHandshakeRejectsIncompatibleMajor(t *testing.T) {
	agent := v4Agent(t, `{"version":"5.0.0","apiVersion":"2.0.0"}`, http.StatusOK)
	_, err := testClient(t, agent.URL, nil).Handshake(context.Background(), "4.0.0")
	var ie *IncompatibleError
	if !errors.As(err, &ie) {
		t.Fatalf("error %v, want IncompatibleError", err)
	}
	msg := err.Error()
	if strings.Contains(msg, "\n") || !strings.Contains(msg, "2.0.0") || !strings.Contains(msg, SupportedAPIRange) {
		t.Errorf("message %q: want one line naming %s and 2.0.0", msg, SupportedAPIRange)
	}
	t.Logf("incompatible: %s", msg)
}

func TestHandshakeCompatible(t *testing.T) {
	agent := v4Agent(t, `{"status":"ok","version":"4.0.0","revision":"abc","apiVersion":"1.0.0"}`, http.StatusOK)
	res, err := testClient(t, agent.URL, nil).Handshake(context.Background(), "4.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if !res.Known || res.AgentVersion != "4.0.0" || res.AgentAPIVersion != "1.0.0" {
		t.Errorf("result %+v", res)
	}
	t.Logf("compatible: %s", res)
}

func TestHandshakeOlderThanV4(t *testing.T) {
	agent := httptest.NewServer(http.NotFoundHandler())
	defer agent.Close()
	_, err := testClient(t, agent.URL, nil).Handshake(context.Background(), "4.0.0")
	var ie *IncompatibleError
	if !errors.As(err, &ie) || !strings.Contains(err.Error(), "older than v4") {
		t.Fatalf("error %v, want IncompatibleError naming v4", err)
	}
	t.Logf("v3 agent: %s", err)
}

// TestHandshakeVersionUnknown: an agent without the status route, or one
// whose status has no version yet, is let through.
func TestHandshakeVersionUnknown(t *testing.T) {
	for name, agent := range map[string]*httptest.Server{
		"no status route":   v4Agent(t, "", 0),
		"no version fields": v4Agent(t, `{"status":"ok"}`, http.StatusOK),
		"status forbidden":  v4Agent(t, `forbidden`, http.StatusForbidden),
	} {
		t.Run(name, func(t *testing.T) {
			res, err := testClient(t, agent.URL, nil).Handshake(context.Background(), "4.0.0")
			if err != nil || res.Known {
				t.Errorf("result %+v, error %v; want unknown and no error", res, err)
			}
			t.Logf("%s: %s", name, res)
		})
	}
}

func TestHandshakeRejectedCredential(t *testing.T) {
	agent := v4Agent(t, `{}`, http.StatusOK)
	c := testClient(t, agent.URL, func(o *Options) { o.Token = "wrong-synthetic-token" })
	_, err := c.Handshake(context.Background(), "4.0.0")
	if !errors.Is(err, ErrCredentialRejected) {
		t.Fatalf("error %v, want ErrCredentialRejected", err)
	}
}

func TestHandshakeUnreachable(t *testing.T) {
	agent := httptest.NewServer(http.NotFoundHandler())
	url := agent.URL
	agent.Close()
	_, err := testClient(t, url, nil).Handshake(context.Background(), "4.0.0")
	var ie *IncompatibleError
	if err == nil || errors.As(err, &ie) || errors.Is(err, ErrCredentialRejected) {
		t.Fatalf("error %v, want an unreachable error", err)
	}
	t.Logf("unreachable: %s", err)
}

func TestHandshakeMinimumCLIVersion(t *testing.T) {
	agent := v4Agent(t, `{"version":"4.2.0","apiVersion":"1.1.0","minimumCliVersion":"4.1.0"}`, http.StatusOK)
	for _, tc := range []struct {
		cli string
		ok  bool
	}{{"4.0.3", false}, {"4.1.0-rc.1", false}, {"4.1.0", true}, {"v4.3.0", true}, {"dev", true}} {
		_, err := testClient(t, agent.URL, nil).Handshake(context.Background(), tc.cli)
		if (err == nil) != tc.ok {
			t.Errorf("CLI %s: error %v, want ok=%v", tc.cli, err, tc.ok)
		}
		if err != nil && !strings.Contains(err.Error(), "4.1.0") {
			t.Errorf("CLI %s: message %q does not name the minimum", tc.cli, err)
		}
	}
}

func TestHandshakeBadAPIVersion(t *testing.T) {
	agent := v4Agent(t, `{"version":"4.0.0","apiVersion":"one"}`, http.StatusOK)
	_, err := testClient(t, agent.URL, nil).Handshake(context.Background(), "4.0.0")
	var ie *IncompatibleError
	if !errors.As(err, &ie) {
		t.Errorf("error %v, want IncompatibleError", err)
	}
}
