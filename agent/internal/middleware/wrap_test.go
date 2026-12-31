package middleware

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRecoveryAnswers500(t *testing.T) {
	h := Recovery()(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("secret detail") }))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	if w.Code != http.StatusInternalServerError || !strings.Contains(w.Body.String(), "internal server error") || strings.Contains(w.Body.String(), "secret") {
		t.Errorf("answer %d %q", w.Code, w.Body)
	}
}

// The logging wrapper keeps connection upgrades working.
func TestLoggerKeepsHijack(t *testing.T) {
	logged := Logger()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Errorf("hijack: %v", err)
			return
		}
		_, _ = io.WriteString(conn, "raw\n")
		_ = conn.Close()
	}))
	// The server doesn't wait for a hijacked connection when it closes, so
	// wait here: the request line is logged after the client has its answer.
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		logged.ServeHTTP(w, r)
	}))
	defer srv.Close()
	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := io.WriteString(conn, "GET / HTTP/1.1\r\nHost: agent.test\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	if line, err := bufio.NewReader(conn).ReadString('\n'); err != nil || line != "raw\n" {
		t.Errorf("read %q, %v", line, err)
	}
	<-done
}

type pusher struct {
	http.ResponseWriter
	target string
}

func (p *pusher) Push(target string, _ *http.PushOptions) error { p.target = target; return nil }

func TestWrapperWithoutSupport(t *testing.T) {
	plain := &responseWriter{ResponseWriter: httptest.NewRecorder()}
	if _, _, err := plain.Hijack(); err == nil {
		t.Error("hijacked a writer that can't be hijacked")
	}
	if err := plain.Push("/x", nil); err != http.ErrNotSupported { //nolint:errorlint // returned as it is
		t.Errorf("push: %v", err)
	}
	p := &pusher{ResponseWriter: httptest.NewRecorder()}
	if err := (&responseWriter{ResponseWriter: p}).Push("/x", nil); err != nil || p.target != "/x" {
		t.Errorf("push reached %q, %v", p.target, err)
	}
}

func TestClientIPUnreadablePeer(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "@socket"
	if got := ClientIP(r, nil); got != "@socket" {
		t.Errorf("client %q", got)
	}
}

func TestCORSUnlistedOrigin(t *testing.T) {
	h := CORS(CORSConfig{AllowOrigins: []string{"https://a.example.com"}})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) }))
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("Origin", "https://b.example.com")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusTeapot || w.Header().Get("Access-Control-Allow-Origin") != "" || w.Header().Get("Vary") != "Origin" {
		t.Errorf("answer %d, headers %v", w.Code, w.Header())
	}
}
