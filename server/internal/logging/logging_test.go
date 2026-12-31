package logging

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
)

func TestLoggerRedactsSecrets(t *testing.T) {
	var buf bytes.Buffer
	log := New(&buf, slog.LevelInfo)
	log.Info("event",
		"Authorization", "Bearer s3cr3t-1",
		"cookie", "session=s3cr3t-2",
		"set-cookie", "session=s3cr3t-3",
		"agent_token", "s3cr3t-4",
		"password", "s3cr3t-5",
		slog.Group("agent", "apiToken", "s3cr3t-6", "name", "edge"),
		"secret_key", "s3cr3t-7",
		"path", "/api/v1/agents",
	)
	out := buf.String()
	if strings.Contains(out, "s3cr3t") {
		t.Fatalf("log holds a secret:\n%s", out)
	}
	var rec map[string]any
	if err := json.Unmarshal(buf.Bytes(), &rec); err != nil {
		t.Fatalf("not JSON: %v", err)
	}
	if rec["Authorization"] != Redacted || rec["path"] != "/api/v1/agents" {
		t.Errorf("record = %v", rec)
	}
	if agent, _ := rec["agent"].(map[string]any); agent["name"] != "edge" || agent["apiToken"] != Redacted {
		t.Errorf("group = %v", rec["agent"])
	}
}

func TestLoggerLevel(t *testing.T) {
	var buf bytes.Buffer
	log := New(&buf, slog.LevelWarn)
	log.Info("hidden")
	log.Warn("shown")
	if strings.Contains(buf.String(), "hidden") || !strings.Contains(buf.String(), "shown") {
		t.Errorf("level not applied:\n%s", buf.String())
	}
}
