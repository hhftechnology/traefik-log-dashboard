package routes

import (
	"net/http"
	"os"

	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/auth"
	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/buildinfo"
	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/state"
	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/utils"
	"github.com/hhftechnology/traefik-log-dashboard/agent/pkg/logs"
)

// HandleStatus serves v3's /api/logs/status. Callers without a credential
// that holds the system scope get only {"status":"ok"}: health belongs to
// /api/v1/health/live (T11.3), and v3 showed every caller the log paths and
// parser counters. With such a credential the v3 body is unchanged.
func (h *Handler) HandleStatus(w http.ResponseWriter, r *http.Request) {
	if !auth.HasScope(r.Context(), auth.ScopeSystem) {
		utils.RespondJSON(w, http.StatusOK, map[string]any{"status": "ok"})
		return
	}
	status := map[string]interface{}{
		"status":             "ok",
		"access_path":        h.config.AccessPath,
		"access_path_exists": pathHasLogs(h.config.AccessPath),
		"error_path":         h.config.ErrorPath,
		"error_path_exists":  pathHasLogs(h.config.ErrorPath),
		"system_monitoring":  h.config.SystemMonitoring,
		"auth_enabled":       !h.config.AuthDisabled,
		"parser_metrics":     logs.GetParserMetrics(),
		"legacy_detected":    h.migration.LegacyDetected,
	}
	if h.migration.LegacyDetected {
		status["migration_notice"] = h.migration.Notice
	}
	if cp := h.state.CheckpointStatus(); cp != nil {
		status["checkpoints"] = cp
	}

	utils.RespondJSON(w, http.StatusOK, status)
}

// pathHasLogs is v3's "exists": a file, or a directory with entries.
func pathHasLogs(p string) bool {
	info, err := os.Stat(p)
	if err != nil {
		return false
	}
	if info.IsDir() {
		entries, _ := os.ReadDir(p)
		return len(entries) > 0
	}
	return true
}

// Source states of the v1 status.
const (
	SourceReading           = "reading"
	SourceWaiting           = "waiting"
	SourceCheckpointCorrupt = "checkpoint_corrupt"
)

// statusV1 is the agent's authenticated status. Version, Revision and
// APIVersion are the build's (#227); a client checks APIVersion's major
// before it reads anything else.
type statusV1 struct {
	Status          string                  `json:"status"`
	Version         string                  `json:"version"`
	Revision        string                  `json:"revision"`
	APIVersion      string                  `json:"apiVersion"`
	Monitoring      string                  `json:"monitoring"`
	AuthEnabled     bool                    `json:"authEnabled"`
	LegacyDetected  bool                    `json:"legacyDetected"`
	MigrationNotice *string                 `json:"migrationNotice"`
	Checkpoints     *state.CheckpointStatus `json:"checkpoints"`
	Sources         []sourceStatusV1        `json:"sources"`
	// ParserMetrics is shown to the system scope only.
	ParserMetrics *logs.ParserMetrics `json:"parserMetrics,omitempty"`
}

// sourceStatusV1 is one configured log source. Paths are host paths and
// are shown to the system scope only.
type sourceStatusV1 struct {
	Kind  string   `json:"kind"`
	State string   `json:"state"`
	Files int      `json:"files"`
	Paths []string `json:"paths,omitempty"`
}

// HandleV1Status serves GET /api/v1/status, which needs a credential of any
// scope: the dashboard's health checker calls it to confirm its token. Each
// source's state is reading (a file to read exists), waiting (none yet) or
// checkpoint_corrupt (durable readers are stopped). Host paths and parser
// counters are shown only to a credential with the system scope.
func (h *Handler) HandleV1Status(w http.ResponseWriter, r *http.Request) {
	if len(r.URL.Query()) > 0 {
		writeV1Error(w, http.StatusBadRequest, "validation_failed", "This operation takes no parameters.", newRequestID())
		return
	}
	detail := auth.HasScope(r.Context(), auth.ScopeSystem)
	build := buildinfo.Get()
	out := statusV1{
		Status:         "ok",
		Version:        build.Version,
		Revision:       build.Revision,
		APIVersion:     build.APIVersion,
		Monitoring:     "disabled",
		AuthEnabled:    !h.config.AuthDisabled,
		LegacyDetected: h.migration.LegacyDetected,
		Checkpoints:    h.state.CheckpointStatus(),
	}
	if h.config.SystemMonitoring {
		out.Monitoring = "enabled"
	}
	if h.migration.LegacyDetected {
		n := h.migration.Notice
		out.MigrationNotice = &n
	}
	corrupt := out.Checkpoints != nil && out.Checkpoints.State == state.CheckpointStateCorrupt
	for _, src := range []struct {
		kind  string
		paths []string
	}{{"access", h.config.AccessPaths()}, {"error", h.config.ErrorPaths()}} {
		s := sourceStatusV1{Kind: src.kind, State: SourceWaiting, Files: len(pageFiles(src.paths, h.config.FollowMaxFiles))}
		switch {
		case corrupt && src.kind == "access":
			s.State = SourceCheckpointCorrupt
		case s.Files > 0:
			s.State = SourceReading
		}
		if detail {
			s.Paths = src.paths
		}
		out.Sources = append(out.Sources, s)
	}
	if detail {
		m := logs.GetParserMetrics()
		out.ParserMetrics = &m
	}
	w.Header().Set("Cache-Control", "no-store")
	utils.RespondJSON(w, http.StatusOK, out)
}
