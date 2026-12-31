package validate

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Each case breaks one rule in a fixture that passes, so the failure can only
// come from that rule.
func TestCheckNamesTheBrokenRule(t *testing.T) {
	s := loadSuite(t)
	const (
		secondID    = "id: c1-agt-fixture-1-g1-o00000412"
		checkpoint  = "c1-agt-fixture-1-g1-o00001290"
		checkpointF = `{"seq":3,"cursor":"` + checkpoint + `","agentId":"agt-fixture-1"`
		endFrame    = `event: end` + "\n" + `data: {"reason":"timeout"`
	)
	for _, tc := range []struct {
		name, fixture, old, new, want string
	}{
		{"not http", "valid-basic", "HTTP/1.1 200 OK", "200 OK", "read the status line"},
		{"truncated body", "error-unauthorized", "Content-Type: application/json", "Content-Type: application/json\nContent-Length: 9000", "read the body"},
		{"no request id", "valid-basic", "X-Request-Id: fixture-valid-basic\n", "", "X-Request-Id \"\" is missing or malformed"},
		{"stream media type", "valid-basic", "text/event-stream", "text/plain", "not text/event-stream"},
		{"cacheable stream", "valid-basic", "no-store", "public", "header Cache-Control"},
		{"buffered stream", "valid-basic", "X-Accel-Buffering: no", "X-Accel-Buffering: yes", "header X-Accel-Buffering"},
		{"unknown event", "valid-basic", "event: checkpoint", "event: progress", `unknown event name "progress"`},
		{"two data lines", "valid-basic", "event: checkpoint\n", "event: checkpoint\ndata: x\n", "this frame has 2"},
		{"log without id", "valid-basic", secondID + "\n", "", "no id field"},
		{"id is not a cursor", "valid-basic", secondID, "id: not a cursor!", "is not a cursor"},
		{"agent changes", "valid-basic", checkpointF, strings.Replace(checkpointF, "agt-fixture-1\"", "agt-fixture-2\"", 1), `agentId "agt-fixture-2" differs`},
		{"offset goes back", "valid-basic", `"offset":412`, `"offset":0`, "offset 0 does not move past offset 0"},
		{"checkpoint cursor", "valid-basic", `"cursor":"` + checkpoint, `"cursor":"c1-agt-fixture-1-g1-o00009999`, "differs from the frame id"},
		{"checkpoint seq", "valid-basic", `{"seq":3,"cursor"`, `{"seq":2,"cursor"`, "seq 2 is not the last log seq 3"},
		{"checkpoint seq too large", "valid-basic", `{"seq":3,"cursor"`, `{"seq":99999999999999999999,"cursor"`, "is not the last log seq 3"},
		{"gap seq", "valid-rotation-gap", `"afterSeq":2`, `"afterSeq":1`, "afterSeq 1 is not the last log seq 2"},
		{"gap with an id", "valid-rotation-gap", "event: gap", "id: c1-x\nevent: gap", "must not carry an id"},
		{"frame after end", "valid-end-timeout", endFrame, endFrame + `,"retryAfterMs":1000,"resumeCursor":"c1-agt-fixture-1-g1-o00000401"}` + "\n\n" + endFrame, "a frame follows the end event"},
		{"error media type", "error-unauthorized", "application/json", "text/html", "not application/json"},
		{"error body not json", "error-unauthorized", `{"error":`, `{"error"`, "not one JSON value"},
		{"error body schema", "error-unauthorized", `"message":`, `"detail":`, "does not match the error schema"},
		{"error code for status", "error-unauthorized", `"error":"unauthorized"`, `"error":"forbidden"`, `status 401 does not carry error code "forbidden"`},
		{"error request id", "error-unauthorized", `"requestId":"fixture-error-unauthorized"`, `"requestId":"another-request"`, "requestId another-request differs"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := os.ReadFile(fixturePath(tc.fixture))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(raw), tc.old) {
				t.Fatalf("fixture %s no longer holds %q", tc.fixture, tc.old)
			}
			err = s.Check([]byte(strings.Replace(string(raw), tc.old, tc.new, 1)))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want a failure containing %q", err, tc.want)
			}
		})
	}
}

// An error event inside a stream carries the request ID of the response.
func TestStreamErrorEventRequestID(t *testing.T) {
	s := loadSuite(t)
	frame := func(id string) []byte {
		return []byte("HTTP/1.1 200 OK\nContent-Type: text/event-stream\nCache-Control: no-store\n" +
			"X-Accel-Buffering: no\nX-Request-Id: req-1\n\nevent: error\n" +
			`data: {"error":"internal","message":"Something failed.","requestId":"` + id + "\"}\n\n")
	}
	if err := s.Check(frame("req-1")); err != nil {
		t.Fatalf("a matching request ID failed: %v", err)
	}
	if err := s.Check(frame("req-2")); err == nil || !strings.Contains(err.Error(), "requestId req-2 differs") {
		t.Fatalf("got %v, want the request ID mismatch", err)
	}
}

func TestCheckFileMissing(t *testing.T) {
	if err := loadSuite(t).CheckFile(filepath.Join(t.TempDir(), "none.sse")); !os.IsNotExist(err) {
		t.Fatalf("got %v, want a not-exist error", err)
	}
}

// Load names the schema it could not compile.
func TestLoadNamesTheMissingSchema(t *testing.T) {
	for _, tc := range []struct{ name, common, want string }{
		{"no event schemas", "", "compile the log event schema"},
		{"no RequestId", `{"$defs":{}}`, "compile RequestId"},
		{"no Cursor", `{"$defs":{"RequestId":{"type":"string"}}}`, "compile Cursor"},
		{"bad pattern", `{"$defs":{"RequestId":{"type":"string","pattern":"("}}}`, "compile RequestId"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			events := filepath.Join(dir, "events")
			if err := os.Mkdir(events, 0o755); err != nil {
				t.Fatal(err)
			}
			if tc.common != "" {
				write := func(name, body string) {
					if err := os.WriteFile(filepath.Join(events, name), []byte(body), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				for _, name := range EventNames {
					write(name+".schema.json", `{"type":"object"}`)
				}
				write("common.schema.json", tc.common)
			}
			if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want a failure containing %q", err, tc.want)
			}
		})
	}
}

func TestParseResponseKeepsHeadAndBody(t *testing.T) {
	got, err := ParseResponse([]byte("HTTP/1.1 404 Not Found\nX-Request-Id: r1\n\nbody\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != http.StatusNotFound || got.Header.Get("X-Request-Id") != "r1" || string(got.Body) != "body\n" {
		t.Fatalf("got %+v", got)
	}
}
