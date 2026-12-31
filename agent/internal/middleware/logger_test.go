package middleware

import (
	"bytes"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hhftechnology/traefik-log-dashboard/agent/pkg/logger"
)

func TestLoggerPreservesFlusherForStreamingHandlers(t *testing.T) {
	handler := Logger()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming not supported", http.StatusInternalServerError)
			return
		}

		w.WriteHeader(http.StatusOK)
		flusher.Flush()
	}))

	req := httptest.NewRequest(http.MethodGet, "/stream", nil)
	recorder := httptest.NewRecorder()

	handler.ServeHTTP(recorder, req)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected status %d, got %d (body=%s)", http.StatusOK, recorder.Code, recorder.Body.String())
	}
}

// TestLoggerOmitsCredentials: the request line holds the method, the path
// without its query, the status and the time, so no credential reaches the
// log whichever header or query parameter carried it.
func TestLoggerOmitsCredentials(t *testing.T) {
	var buf bytes.Buffer
	prev := logger.Log
	logger.Log = log.New(&buf, "", 0)
	t.Cleanup(func() { logger.Log = prev })

	secrets := []string{"bearer-secret-1", "agent-secret-2", "basic-secret-3", "cookie-secret-4", "tokentokentoken5", "ididididid6", "qqqqqqqq7"}
	req := httptest.NewRequest(http.MethodGet, "/api/logs/access?token=qqqqqqqq7&p_token=ididididid6.tokentokentoken5", nil)
	req.Header.Set("Authorization", "Bearer bearer-secret-1")
	req.Header.Set("X-Agent-Token", "agent-secret-2")
	req.Header.Add("Proxy-Authorization", "Basic basic-secret-3")
	req.Header.Set("Cookie", "session=cookie-secret-4")
	req.Header.Set("P-Access-Token", "tokentokentoken5")
	req.Header.Set("P-Access-Token-Id", "ididididid6")
	Logger()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })).ServeHTTP(httptest.NewRecorder(), req)

	out := buf.String()
	if !strings.Contains(out, "GET /api/logs/access 418") {
		t.Fatalf("request line missing: %q", out)
	}
	for _, s := range secrets {
		if strings.Contains(out, s) {
			t.Errorf("log holds %q: %q", s, out)
		}
	}
}
