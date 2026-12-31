package agentclient

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func opsServer(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, "synthetic-agent-secret", Options{OpTimeout: 300 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.CloseIdleConnections)
	return c
}

func TestOpsAnswerBounded(t *testing.T) {
	c := opsServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[],"pad":"` + strings.Repeat("x", maxSmallBytes) + `"}`))
	})
	if _, err := c.LogFiles(t.Context()); !errors.Is(err, ErrIncompatible) {
		t.Fatalf("oversized answer: %v", err)
	}
}

func TestOpsContentTypeAndStatus(t *testing.T) {
	c := opsServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case OpSystem:
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>"))
		case OpLogFiles:
			w.Header().Set("Retry-After", "7")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":"rate_limited","message":"slow down"}`))
		default:
			time.Sleep(time.Second)
		}
	})
	if _, err := c.System(t.Context()); !errors.Is(err, ErrIncompatible) {
		t.Fatalf("html answer: %v", err)
	}
	var se *StatusError
	if _, err := c.LogFiles(t.Context()); !errors.As(err, &se) || se.Status != 429 || se.Code != "rate_limited" || se.RetryAfter != 7*time.Second {
		t.Fatalf("429: %#v", err)
	}
	if _, err := c.ErrorLogs(t.Context(), PageQuery{}); !errors.Is(err, ErrTimeout) {
		t.Fatalf("slow agent: %v", err)
	}
}

func TestOpsQueryOnlyNamedValues(t *testing.T) {
	got := make(chan string, 1)
	c := opsServer(t, func(w http.ResponseWriter, r *http.Request) {
		got <- r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[],"nextCursor":null}`))
	})
	from := time.Date(2026, 1, 2, 3, 4, 5, 678e6, time.UTC)
	_, err := c.AccessLogs(t.Context(), PageQuery{Cursor: "c1", Limit: 5, From: from, To: from.Add(time.Hour),
		Filters: map[string]string{"status": "5xx", "host": ""}})
	if err != nil {
		t.Fatal(err)
	}
	if q := <-got; q != "cursor=c1&from=2026-01-02T03%3A04%3A05.678Z&limit=5&status=5xx&to=2026-01-02T04%3A04%3A05.678Z" {
		t.Fatalf("query %s", q)
	}
	if _, err := c.LogFile(t.Context(), "access.log", "", 0); err != nil {
		t.Fatal(err)
	}
	if q := <-got; q != "" {
		t.Fatalf("file query %s", q)
	}
}
