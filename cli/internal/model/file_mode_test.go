package model

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/cli/internal/config"
	"github.com/hhftechnology/traefik-log-dashboard/cli/internal/logs"
)

// File mode reads both logs and keeps only the records of the period.
func TestFileModeFiltersByWindow(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	access := write("access.log", `{"RequestPath":"/old","StartUTC":"2026-01-15T10:00:00Z"}
{"RequestPath":"/in","StartUTC":"2026-01-15T12:00:00Z"}
{"RequestPath":"/no-time"}
`)
	errorLog := write("traefik.log", `{"level":"error","time":"2026-01-15T10:00:00Z","message":"old"}
{"level":"error","time":"2026-01-15T12:00:00Z","message":"in"}
`)
	cfg := &config.Config{FileMode: true, MaxLogs: 10, AccessLogPath: access, ErrorLogPath: errorLog, ErrorLogSet: true}
	from := time.Date(2026, 1, 15, 11, 0, 0, 0, time.UTC)

	all, err := NewService(cfg, nil).Fetch(context.Background(), FetchRequest{})
	if err != nil || len(all.Access) != 3 || len(all.Errors) != 2 {
		t.Fatalf("every record: %d access, %d errors, %v", len(all.Access), len(all.Errors), err)
	}
	got, err := NewService(cfg, nil).Fetch(context.Background(), FetchRequest{Window: logs.Window{From: from}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Access) != 1 || got.Access[0].RequestPath != "/in" || len(got.Errors) != 1 || got.Errors[0].Message != "in" {
		t.Fatalf("since %s: %+v", from, got)
	}

	cfg.ErrorLogPath = filepath.Join(dir, "none")
	if _, err := NewService(cfg, nil).Fetch(context.Background(), FetchRequest{}); err == nil || !strings.HasPrefix(err.Error(), "error log:") {
		t.Errorf("missing error log: %v", err)
	}
	cfg.AccessLogPath = filepath.Join(dir, "none")
	if _, err := NewService(cfg, nil).Fetch(context.Background(), FetchRequest{}); err == nil || !strings.HasPrefix(err.Error(), "access log:") {
		t.Errorf("missing access log: %v", err)
	}
}

func TestAgentModeNeedsAClient(t *testing.T) {
	if _, err := NewService(&config.Config{}, nil).Fetch(context.Background(), FetchRequest{}); err == nil {
		t.Error("no error without an agent client")
	}
}
