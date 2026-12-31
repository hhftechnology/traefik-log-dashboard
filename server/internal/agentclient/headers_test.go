package agentclient

import (
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

// TestProxyStripsClientCredentials checks the exact header set of a request
// to an agent: the allowlist and the transport's Accept-Encoding, nothing
// else, and the credential only in X-Agent-Token.
func TestProxyStripsClientCredentials(t *testing.T) {
	got := make(chan http.Header, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got <- r.Header.Clone()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, ": stream-start\n\n")
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, "synthetic-agent-secret", Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.CloseIdleConnections)

	ctx := WithRequestID(t.Context(), "01JTESTREQUEST")
	s, err := c.OpenLogStream(ctx, "cursor-1", 10)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	h := <-got
	keys := slices.Sorted(maps.Keys(h))
	want := []string{"Accept", "Accept-Encoding", "Last-Event-Id", "User-Agent", "X-Agent-Token", "X-Request-Id"}
	if !slices.Equal(keys, want) {
		t.Fatalf("headers %v, want exactly %v", keys, want)
	}
	if h.Get("X-Agent-Token") != "synthetic-agent-secret" || h.Get("Authorization") != "" || h.Get("Last-Event-ID") != "cursor-1" {
		t.Fatalf("headers %v", h)
	}

	// A bad request ID is dropped; no resume, no token: fewer headers.
	c2, _ := New(srv.URL, "", Options{})
	t.Cleanup(c2.CloseIdleConnections)
	s, err = c2.OpenLogStream(WithRequestID(t.Context(), "bad id\n"), "", 0)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	if keys := slices.Sorted(maps.Keys(<-got)); !slices.Equal(keys, []string{"Accept", "Accept-Encoding", "User-Agent"}) {
		t.Fatalf("headers %v", keys)
	}
}
