package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/logging"
)

var requestIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

// newTestHandler builds the API handler with a JSON logger writing to logs.
func newTestHandler(t *testing.T, logs *bytes.Buffer, readiness *Readiness) http.Handler {
	t.Helper()
	if readiness == nil {
		readiness = NewReadiness()
	}
	return NewHandler(Options{
		Logger:       logging.New(logs, slog.LevelDebug),
		MaxBodyBytes: 64,
		Readiness:    readiness,
	})
}

// decodeError reads an Error body and checks the fields every error carries.
func decodeError(t *testing.T, rec *httptest.ResponseRecorder) gen.Error {
	t.Helper()
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	var body gen.Error
	dec := json.NewDecoder(rec.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		t.Fatalf("body is not an Error: %v", err)
	}
	if body.Error == "" || body.Message == "" {
		t.Errorf("Error lacks a code or message: %+v", body)
	}
	if body.RequestId == "" || body.RequestId != rec.Header().Get("X-Request-Id") {
		t.Errorf("Error requestId %q does not match header %q", body.RequestId, rec.Header().Get("X-Request-Id"))
	}
	return body
}

// accessLog returns the access log record for the request with this ID.
func accessLog(t *testing.T, logs *bytes.Buffer, id string) map[string]any {
	t.Helper()
	for line := range strings.SplitSeq(strings.TrimSpace(logs.String()), "\n") {
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("log line is not JSON: %q", line)
		}
		if rec["msg"] == "request" && rec["request_id"] == id {
			return rec
		}
	}
	t.Fatalf("no access log record for request %q in:\n%s", id, logs.String())
	return nil
}

func TestRequestIDMiddleware(t *testing.T) {
	cases := []struct {
		name    string
		inbound *string
		echoed  bool
	}{
		{"valid ID echoed", ptr("01JF8ZQ3V6Y2N9C4K7M5T1R0XB"), true},
		{"valid ID with punctuation echoed", ptr("trace-1.2:3_x"), true},
		{"missing ID generated", nil, false},
		{"empty ID replaced", ptr(""), false},
		{"leading dot replaced", ptr(".abc"), false},
		{"space replaced", ptr("abc def"), false},
		{"too long replaced", ptr(strings.Repeat("a", 129)), false},
		{"newline replaced", ptr("abc\nInjected: yes"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			h := newTestHandler(t, &logs, nil)
			req := httptest.NewRequest(http.MethodGet, "/api/v1/health/live", nil)
			if tc.inbound != nil {
				req.Header["X-Request-Id"] = []string{*tc.inbound}
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			got := rec.Header().Get("X-Request-Id")
			if !requestIDPattern.MatchString(got) {
				t.Fatalf("response ID %q does not match the RequestId pattern", got)
			}
			if tc.echoed && got != *tc.inbound {
				t.Errorf("ID = %q, want the inbound %q", got, *tc.inbound)
			}
			if !tc.echoed && tc.inbound != nil && got == *tc.inbound {
				t.Errorf("invalid inbound ID %q was echoed", got)
			}
			entry := accessLog(t, &logs, got)
			if entry["status"] != float64(http.StatusOK) {
				t.Errorf("access log status = %v", entry["status"])
			}
		})
	}

	t.Run("generated IDs differ", func(t *testing.T) {
		seen := map[string]bool{}
		for range 1000 {
			id := newRequestID()
			if !requestIDPattern.MatchString(id) || len(id) != 26 {
				t.Fatalf("generated ID %q is not a 26-character RequestId", id)
			}
			if seen[id] {
				t.Fatalf("generated ID %q twice", id)
			}
			seen[id] = true
		}
	})

	t.Run("ID reaches handlers through the context", func(t *testing.T) {
		var seen string
		h := withRequestID(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			seen = RequestIDFrom(r.Context())
		}))
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("X-Request-Id", "abc")
		h.ServeHTTP(httptest.NewRecorder(), req)
		if seen != "abc" {
			t.Errorf("RequestIDFrom = %q, want abc", seen)
		}
	})

	t.Run("access log leaves out query and credentials", func(t *testing.T) {
		var logs bytes.Buffer
		h := newTestHandler(t, &logs, nil)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/health/live?token=s3cr3t-query", nil)
		req.Header.Set("Authorization", "Bearer s3cr3t-header")
		req.Header.Set("Cookie", "session=s3cr3t-cookie")
		req.Header.Set("X-Request-Id", "redact-1")
		h.ServeHTTP(httptest.NewRecorder(), req)
		if strings.Contains(logs.String(), "s3cr3t") {
			t.Errorf("logs hold a credential:\n%s", logs.String())
		}
		if accessLog(t, &logs, "redact-1")["path"] != "/api/v1/health/live" {
			t.Errorf("path not logged")
		}
	})
}

// recordingMux collects the patterns the generated code registers.
type recordingMux struct{ patterns []string }

func (m *recordingMux) HandleFunc(pattern string, _ func(http.ResponseWriter, *http.Request)) {
	m.patterns = append(m.patterns, pattern)
}

func (m *recordingMux) ServeHTTP(http.ResponseWriter, *http.Request) {}

// pathParam matches {name} segments, which the test fills with a valid Id.
var pathParam = regexp.MustCompile(`\{[^}]+\}`)

func TestUnimplementedOperationsReturnTypedError(t *testing.T) {
	var rec recordingMux
	gen.HandlerWithOptions(gen.NewStrictHandler(nil, nil), gen.StdHTTPServerOptions{BaseRouter: &rec, BaseURL: BaseURL})
	slices.Sort(rec.patterns)

	ops := reflect.TypeFor[gen.StrictServerInterface]().NumMethod()
	if len(rec.patterns) != ops {
		t.Fatalf("the generated server registers %d routes for %d operations", len(rec.patterns), ops)
	}
	for pattern := range implemented {
		if !slices.Contains(rec.patterns, pattern) {
			t.Errorf("implemented %q is not a generated route", pattern)
		}
	}

	var logs bytes.Buffer
	h := newTestHandler(t, &logs, nil)
	notImplemented := 0
	for _, pattern := range rec.patterns {
		t.Run(pattern, func(t *testing.T) {
			method, path, _ := strings.Cut(pattern, " ")
			path = pathParam.ReplaceAllString(path, "x_1")
			req := httptest.NewRequest(method, path, strings.NewReader("{}"))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)

			if implemented[pattern] {
				if w.Code == http.StatusNotImplemented || w.Code == http.StatusNotFound {
					t.Errorf("implemented %s answered %d", pattern, w.Code)
				}
				return
			}
			notImplemented++
			if w.Code != http.StatusNotImplemented {
				t.Fatalf("status = %d, want 501; body %s", w.Code, w.Body)
			}
			body := decodeError(t, w)
			if body.Error != "not_implemented" {
				t.Errorf("error code = %q, want not_implemented", body.Error)
			}
			if body.Details == nil || (*body.Details)["operation"] != pattern {
				t.Errorf("details = %v, want operation %q", body.Details, pattern)
			}
		})
	}
	if want := ops - len(implemented); notImplemented != want {
		t.Errorf("%d operations answered 501, want %d", notImplemented, want)
	}
}

func TestUnknownAPIPaths(t *testing.T) {
	var logs bytes.Buffer
	h := newTestHandler(t, &logs, nil)

	cases := []struct {
		method, path string
		status       int
		code         string
		allow        string
	}{
		{http.MethodGet, "/api/v1/nope", http.StatusNotFound, "not_found", ""},
		{http.MethodGet, "/api/legacy/thing", http.StatusNotFound, "not_found", ""},
		{http.MethodGet, "/api/", http.StatusNotFound, "not_found", ""},
		{http.MethodPost, "/api/v1/health/live", http.StatusMethodNotAllowed, "method_not_allowed", "GET, HEAD"},
		{http.MethodDelete, "/api/v1/agents", http.StatusMethodNotAllowed, "method_not_allowed", "GET, HEAD, POST"},
	}
	for _, tc := range cases {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
			if w.Code != tc.status {
				t.Fatalf("status = %d, want %d", w.Code, tc.status)
			}
			if body := decodeError(t, w); body.Error != tc.code {
				t.Errorf("code = %q, want %q", body.Error, tc.code)
			}
			if got := w.Header().Get("Allow"); got != tc.allow {
				t.Errorf("Allow = %q, want %q", got, tc.allow)
			}
		})
	}
}

func TestPanicReturnsTypedInternalError(t *testing.T) {
	var logs bytes.Buffer
	h := chain(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("secret detail that must not reach the client")
	}), logging.New(&logs, slog.LevelDebug), 64)

	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/x", nil))
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", w.Code)
	}
	body := decodeError(t, w)
	if body.Error != "internal" || strings.Contains(body.Message, "secret") {
		t.Errorf("body = %+v", body)
	}
	if !strings.Contains(logs.String(), `"msg":"panic serving request"`) {
		t.Errorf("panic not logged:\n%s", logs.String())
	}
}

func TestRequestBodyIsBounded(t *testing.T) {
	var logs bytes.Buffer
	var readErr error
	h := chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, readErr = io.ReadAll(r.Body)
		if readErr != nil {
			writeRequestError(w, r, readErr)
		}
	}), logging.New(&logs, slog.LevelDebug), 16)

	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/x", strings.NewReader(strings.Repeat("x", 17))))
	var maxErr *http.MaxBytesError
	if !errors.As(readErr, &maxErr) {
		t.Fatalf("read error = %v, want *http.MaxBytesError", readErr)
	}
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413", w.Code)
	}
	if body := decodeError(t, w); body.Error != "payload_too_large" {
		t.Errorf("code = %q", body.Error)
	}
}

func TestReadinessReflectsChecks(t *testing.T) {
	type check struct {
		name     string
		required bool
		err      error
	}
	cases := []struct {
		name   string
		checks []check
		status int
		state  gen.HealthReadyStatus
	}{
		{"no checks is ready", nil, http.StatusOK, "ok"},
		{"passing required check", []check{{"store", true, nil}}, http.StatusOK, "ok"},
		{"failing optional check stays ready", []check{{"store", true, nil}, {"geoip", false, errors.New("no database")}}, http.StatusOK, "ok"},
		{"failing required check is not ready", []check{{"store", true, errors.New("locked")}, {"geoip", false, nil}}, http.StatusServiceUnavailable, "not_ready"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := NewReadiness()
			for _, c := range tc.checks {
				r.Register(c.name, c.required, func(context.Context) error { return c.err })
			}
			var logs bytes.Buffer
			w := httptest.NewRecorder()
			newTestHandler(t, &logs, r).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/health/ready", nil))
			if w.Code != tc.status {
				t.Fatalf("status = %d, want %d; body %s", w.Code, tc.status, w.Body)
			}
			if w.Header().Get("X-Request-Id") == "" {
				t.Error("no X-Request-Id header")
			}
			var body gen.HealthReady
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatalf("body: %v", err)
			}
			if body.Status != tc.state {
				t.Errorf("status = %q, want %q", body.Status, tc.state)
			}
			if len(body.Checks) != len(tc.checks) {
				t.Fatalf("%d checks reported, want %d", len(body.Checks), len(tc.checks))
			}
			for i, c := range tc.checks {
				got := body.Checks[i]
				if got.Name != c.name || got.Required != c.required {
					t.Errorf("check %d = %+v", i, got)
				}
				wantStatus := gen.HealthCheckStatus("ok")
				if c.err != nil {
					wantStatus = "failing"
				}
				if got.Status != wantStatus {
					t.Errorf("check %s status = %q, want %q", c.name, got.Status, wantStatus)
				}
				if c.err != nil && got.Message.MustGet() != c.err.Error() {
					t.Errorf("check %s message = %v", c.name, got.Message)
				}
				if c.err == nil && !got.Message.IsNull() {
					t.Errorf("passing check %s has a message", c.name)
				}
				if _, err := got.DurationMs.Get(); err != nil {
					t.Errorf("check %s has no duration", c.name)
				}
			}
			if body.Agents.Configured != 0 || !body.Agents.Reachable.IsNull() || !body.Agents.Unreachable.IsNull() {
				t.Errorf("agents = %+v, want 0 configured and null counts", body.Agents)
			}
		})
	}

	t.Run("slow check times out", func(t *testing.T) {
		r := NewReadiness()
		r.timeout = 10 * time.Millisecond
		r.Register("slow", true, func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		})
		report, ready := r.Report(context.Background())
		if ready || report.Checks[0].Status != "failing" {
			t.Errorf("slow check: ready=%v %+v", ready, report.Checks[0])
		}
	})

	t.Run("long message is cut", func(t *testing.T) {
		r := NewReadiness()
		r.Register("chatty", true, func(context.Context) error { return errors.New(strings.Repeat("é", 600)) })
		report, _ := r.Report(context.Background())
		if n := len([]rune(report.Checks[0].Message.MustGet())); n > 512 {
			t.Errorf("message has %d characters, want at most 512", n)
		}
	})

	t.Run("panicking check fails instead of crashing", func(t *testing.T) {
		r := NewReadiness()
		r.Register("broken", true, func(context.Context) error { panic("boom") })
		report, ready := r.Report(context.Background())
		if ready || report.Checks[0].Status != "failing" {
			t.Errorf("panicking check: ready=%v %+v", ready, report.Checks[0])
		}
	})

	t.Run("live is always ok", func(t *testing.T) {
		r := NewReadiness()
		r.Register("store", true, func(context.Context) error { return errors.New("down") })
		var logs bytes.Buffer
		w := httptest.NewRecorder()
		newTestHandler(t, &logs, r).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/health/live", nil))
		if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"status":"ok"}` {
			t.Errorf("live = %d %s", w.Code, w.Body)
		}
	})
}

func TestNewServerSetsLimits(t *testing.T) {
	s := NewServer(":0", http.NotFoundHandler(), nil)
	if s.ReadHeaderTimeout <= 0 || s.ReadTimeout <= 0 || s.WriteTimeout <= 0 || s.IdleTimeout <= 0 || s.MaxHeaderBytes <= 0 {
		t.Errorf("server without limits: %+v", s)
	}
}

func TestStreamsCanLiftWriteDeadline(t *testing.T) {
	srv := httptest.NewUnstartedServer(nil)
	srv.Config = NewServer("", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// The access log wrapper must not hide the connection's controls.
		if err := LiftWriteDeadline(w); err != nil {
			t.Errorf("LiftWriteDeadline: %v", err)
		}
	}), nil)
	srv.Config.Handler = withAccessLog(srv.Config.Handler, slog.New(slog.DiscardHandler))
	srv.Start()
	defer srv.Close()
	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
}

func ptr(s string) *string { return &s }
