package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/statedir"
)

type logLines []map[string]any

func newLog() (*slog.Logger, *bytes.Buffer) {
	var buf bytes.Buffer
	return slog.New(slog.NewJSONHandler(&buf, nil)), &buf
}

func parse(t *testing.T, buf *bytes.Buffer) logLines {
	t.Helper()
	var out logLines
	for line := range strings.SplitSeq(strings.TrimSpace(buf.String()), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		out = append(out, m)
	}
	return out
}

func options(data string) statedir.Options {
	return statedir.Options{
		Dir:        filepath.Join(data, "v4", "dashboard"),
		LegacyRoot: data,
		Reserved:   []string{filepath.Join(data, "v4", "agent")},
	}
}

// TestReadOnlyStateFailsReadiness checks the wiring: a state directory that
// cannot be created keeps the process up, and the readiness report answers
// not ready with a "state" check that names the problem without a path.
func TestReadOnlyStateFailsReadiness(t *testing.T) {
	data := t.TempDir()
	// A plain file where <data>/v4 should be blocks the directory for any
	// user, root included.
	if err := os.WriteFile(filepath.Join(data, "v4"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := httpapi.NewReadiness()
	log, buf := newLog()
	st, err := openState(context.Background(), options(data), func(n string, c httpapi.CheckFunc) { r.Register(n, true, c) }, log)
	if err != nil || st != nil {
		t.Fatalf("openState = %v, %v; want no state and no error", st, err)
	}
	report, ready := r.Report(context.Background())
	if ready {
		t.Fatal("readiness passed with an unusable state directory")
	}
	if len(report.Checks) != 1 || report.Checks[0].Name != "state" || report.Checks[0].Status == "ok" {
		t.Fatalf("checks %+v", report.Checks)
	}
	if msg, err := report.Checks[0].Message.Get(); err != nil || msg == "" || strings.Contains(msg, data) {
		t.Errorf("check message %q (%v) is missing or shows a path", msg, err)
	}
	lines := parse(t, buf)
	if len(lines) != 1 || lines[0]["level"] != "ERROR" {
		t.Errorf("log %v, want one error line", lines)
	}
}

func TestUnsafeStateDirStopsStart(t *testing.T) {
	data := t.TempDir()
	o := options(data)
	o.Dir = data
	registered := false
	log, _ := newLog()
	_, err := openState(context.Background(), o, func(string, httpapi.CheckFunc) { registered = true }, log)
	var ce *statedir.ConfigError
	if !errors.As(err, &ce) || registered {
		t.Fatalf("openState = %v (registered %v), want a ConfigError and no check", err, registered)
	}
}

// TestMigrationNoticeLoggedOnce starts twice next to v3 data: the first
// start logs the notice as a warning, the second only an info line.
func TestMigrationNoticeLoggedOnce(t *testing.T) {
	data := t.TempDir()
	if err := os.WriteFile(filepath.Join(data, "dashboard.db"), []byte("synthetic"), 0o600); err != nil {
		t.Fatal(err)
	}
	var checks []httpapi.CheckFunc
	reg := func(_ string, c httpapi.CheckFunc) { checks = append(checks, c) }

	log, buf := newLog()
	if _, err := openState(context.Background(), options(data), reg, log); err != nil {
		t.Fatal(err)
	}
	first := parse(t, buf)
	if len(first) != 1 || first[0]["level"] != "WARN" || first[0]["msg"] != statedir.NoticeText || first[0]["legacy_detected"] != true {
		t.Fatalf("first start log %v", first)
	}

	log, buf = newLog()
	if _, err := openState(context.Background(), options(data), reg, log); err != nil {
		t.Fatal(err)
	}
	second := parse(t, buf)
	if len(second) != 1 || second[0]["level"] != "INFO" || second[0]["msg"] != "v4 state reused" || second[0]["legacy_detected"] != true {
		t.Fatalf("second start log %v", second)
	}
	if second[0]["install_id"] != first[0]["install_id"] {
		t.Error("install ID changed between starts")
	}
	for i, c := range checks {
		if err := c(context.Background()); err != nil {
			t.Errorf("check %d: %v", i, err)
		}
	}
}

func TestFreshInstallLogsCreated(t *testing.T) {
	data := t.TempDir()
	log, buf := newLog()
	if _, err := openState(context.Background(), options(data), func(string, httpapi.CheckFunc) {}, log); err != nil {
		t.Fatal(err)
	}
	lines := parse(t, buf)
	if len(lines) != 1 || lines[0]["msg"] != "v4 state created" || lines[0]["legacy_detected"] != false {
		t.Fatalf("log %v", lines)
	}
}
