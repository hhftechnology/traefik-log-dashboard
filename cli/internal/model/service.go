package model

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/cli/internal/agentclient"
	"github.com/hhftechnology/traefik-log-dashboard/cli/internal/config"
	"github.com/hhftechnology/traefik-log-dashboard/cli/internal/logs"
	"github.com/hhftechnology/traefik-log-dashboard/cli/internal/logs/traefik"
)

// Source is where the dashboard's data comes from.
type Source int

const (
	// SourceAgent reads the agent's v1 operations.
	SourceAgent Source = iota
	// SourceDemo generates synthetic data and never contacts an agent.
	SourceDemo
	// SourceFile reads Traefik's log files from disk, read only, and never
	// contacts an agent.
	SourceFile
)

// Record counts per fetch.
const (
	// maxErrorRecords is how many of Traefik's own log records are read,
	// as in v3.
	maxErrorRecords = 100
	// demoRecords is how many demo access records are generated, as the d
	// key always did.
	demoRecords = 100
)

// Snapshot is the data of one fetch.
type Snapshot struct {
	Access []logs.TraefikLog
	Errors []logs.ErrorRecord
	System *logs.SystemStats
	// SystemDenied: the token lacks the system scope.
	SystemDenied bool
}

// FetchRequest says what one fetch reads.
type FetchRequest struct {
	// Demo switches to demo data whatever the configured source (the d key).
	Demo bool
	// System asks the agent for host resources.
	System bool
	// Window limits the records to a period.
	Window logs.Window
}

// Service is the one way the model reads data: from the agent, the demo
// generator or the log files.
type Service struct {
	agent *agentclient.Client

	fileMode      bool
	maxLogs       int
	accessLogPath string
	errorLogPath  string // "" when no error log is read in file mode
}

// NewService returns the data service for cfg, reading the agent through
// agent.
func NewService(cfg *config.Config, agent *agentclient.Client) *Service {
	s := &Service{
		agent:         agent,
		fileMode:      cfg.FileMode,
		maxLogs:       cfg.MaxLogs,
		accessLogPath: cfg.AccessLogPath,
	}
	if cfg.ErrorLogSet {
		s.errorLogPath = cfg.ErrorLogPath
	}
	return s
}

// Source returns where a fetch with demo set as given reads from.
func (s *Service) Source(demo bool) Source {
	switch {
	case demo:
		return SourceDemo
	case s.fileMode:
		return SourceFile
	default:
		return SourceAgent
	}
}

// Fetch reads one snapshot. Agent requests end with ctx.
func (s *Service) Fetch(ctx context.Context, r FetchRequest) (Snapshot, error) {
	switch s.Source(r.Demo) {
	case SourceDemo:
		return s.fetchDemo(r.Window), nil
	case SourceFile:
		return s.fetchFile(r.Window)
	default:
		return s.fetchAgent(ctx, r)
	}
}

// fetchAgent reads the agent's v1 operations. A token without the system
// scope gets 403 on the system report; that card is then left out.
func (s *Service) fetchAgent(ctx context.Context, r FetchRequest) (Snapshot, error) {
	if s.agent == nil {
		return Snapshot{}, errors.New("no agent client")
	}
	access, err := logs.FetchAccessLogs(ctx, s.agent, s.maxLogs, r.Window)
	if err != nil {
		return Snapshot{}, err
	}
	errs, err := logs.FetchErrorLogs(ctx, s.agent, maxErrorRecords, r.Window)
	if err != nil {
		return Snapshot{}, err
	}
	snap := Snapshot{Access: access, Errors: errs}
	if r.System {
		snap.System, err = logs.FetchSystemStats(ctx, s.agent)
		var se *agentclient.StatusError
		snap.SystemDenied = errors.As(err, &se) && se.Code == http.StatusForbidden
	}
	return snap, nil
}

// fetchDemo generates demo data. It never contacts an agent.
func (s *Service) fetchDemo(w logs.Window) Snapshot {
	return Snapshot{
		Access: filterAccess(logs.GenerateDemoLogs(demoRecords), w),
		Errors: demoErrorRecords(),
		System: demoSystemStats(),
	}
}

// fetchFile reads the end of the access log, and of the error log when one
// is configured. The files are opened read only.
func (s *Service) fetchFile(w logs.Window) (Snapshot, error) {
	access, err := traefik.ReadAccessLog(s.accessLogPath, s.maxLogs)
	if err != nil {
		return Snapshot{}, fmt.Errorf("access log: %w", err)
	}
	snap := Snapshot{Access: filterAccess(access, w)}
	if s.errorLogPath != "" {
		errs, err := traefik.ReadErrorLog(s.errorLogPath, maxErrorRecords)
		if err != nil {
			return Snapshot{}, fmt.Errorf("error log: %w", err)
		}
		snap.Errors = filterErrors(errs, w)
	}
	return snap, nil
}

// filterAccess keeps the records in w. With a limited window a record
// whose time can't be read is left out.
func filterAccess(in []logs.TraefikLog, w logs.Window) []logs.TraefikLog {
	if w == (logs.Window{}) {
		return in
	}
	out := in[:0:0]
	for _, l := range in {
		if t, ok := parseTimestamp(l.StartUTC); ok && w.Contains(t) {
			out = append(out, l)
		}
	}
	return out
}

func filterErrors(in []logs.ErrorRecord, w logs.Window) []logs.ErrorRecord {
	if w == (logs.Window{}) {
		return in
	}
	out := in[:0:0]
	for _, e := range in {
		if t, ok := parseTimestamp(e.Time); ok && w.Contains(t) {
			out = append(out, e)
		}
	}
	return out
}

// demoErrorRecords returns a few synthetic Traefik log records.
func demoErrorRecords() []logs.ErrorRecord {
	now := time.Now().UTC()
	at := func(ago time.Duration) string { return now.Add(-ago).Format(time.RFC3339) }
	return []logs.ErrorRecord{
		{Time: at(9 * time.Minute), Level: "warn", Message: "service has no healthy server", Source: "api-service@docker"},
		{Time: at(6 * time.Minute), Level: "error", Message: "502 Bad Gateway: dial tcp 10.0.0.12:8080: connection refused", Source: "web-service@docker"},
		{Time: at(4 * time.Minute), Level: "info", Message: "configuration reloaded", Source: "docker"},
		{Time: at(2 * time.Minute), Level: "error", Message: "504 Gateway Timeout after 30s", Source: "api-service@docker"},
		{Time: at(1 * time.Minute), Level: "warn", Message: "certificate expires in 14 days", Source: "acme"},
	}
}

// demoSystemStats returns synthetic host resources.
func demoSystemStats() *logs.SystemStats {
	return &logs.SystemStats{
		CPU: logs.CPUStats{
			UsagePercent: 45.5,
			Cores:        8,
		},
		Memory: logs.MemoryStats{
			Total:       16_000_000_000,
			Available:   8_000_000_000,
			Used:        8_000_000_000,
			UsedPercent: 50.0,
			Free:        8_000_000_000,
		},
		Disk: logs.DiskStats{
			Total:       500_000_000_000,
			Used:        300_000_000_000,
			Free:        200_000_000_000,
			UsedPercent: 60.0,
		},
	}
}
