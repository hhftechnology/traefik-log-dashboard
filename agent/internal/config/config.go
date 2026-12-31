// Package config handles configuration loading from environment variables.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/agent/pkg/logger"
	"github.com/hhftechnology/traefik-log-dashboard/agent/pkg/logs"
	"github.com/joho/godotenv"
)

// Config holds the application configuration
type Config struct {
	// ListenAddr is the host:port the agent binds: TRAEFIK_LOG_DASHBOARD_LISTEN_ADDR,
	// else ":"+PORT (deprecated), else ":5000".
	ListenAddr string

	// Warnings lists deprecated settings that were used. Log them at start.
	Warnings []string

	// Log paths
	AccessPath string
	ErrorPath  string

	// Authentication. AuthToken (TRAEFIK_LOG_DASHBOARD_AUTH_TOKEN) is one
	// credential with every scope; AuthTokensFile
	// (TRAEFIK_LOG_DASHBOARD_AUTH_TOKENS_FILE) lists scoped credentials and is
	// reloaded when it changes. Without either the agent does not start,
	// unless AuthDisabled (TRAEFIK_LOG_DASHBOARD_AUTH_DISABLED=true) turns
	// authentication off on purpose.
	AuthToken      string
	AuthTokensFile string
	AuthDisabled   bool

	// TrustedProxies are the peers whose X-Forwarded-For is read, for rate
	// limiting (TRAEFIK_LOG_DASHBOARD_TRUSTED_PROXIES: comma-separated CIDR
	// ranges or addresses; empty trusts none).
	TrustedProxies []netip.Prefix

	// System monitoring
	SystemMonitoring bool
	MonitorInterval  int
	// DiskPaths are the paths whose filesystems the system report measures
	// (TRAEFIK_LOG_DASHBOARD_DISK_PATHS, comma-separated absolute paths).
	// Empty means the default: the access log directory and StateDir (#99;
	// v3 measured "/", which in a container is not the host's log disk).
	DiskPaths []string

	// Log parsing
	LogFormat string

	// Streaming / batching
	StreamBatchLines       int
	StreamFlushIntervalMS  int
	StreamMaxClients       int
	StreamMaxDurationSec   int
	StreamMaxBytesPerBatch int

	// State persistence. StateDir is the agent's own v4 directory, set by
	// TRAEFIK_LOG_DASHBOARD_STATE_DIR or <dir of POSITION_FILE>/v4/agent.
	// CheckpointFile is where v4 keeps named readers' checkpoints, inside
	// StateDir. LegacyPositionFile is v3's POSITION_FILE: v4 only checks
	// whether it exists and never reads or writes it.
	StateDir           string
	CheckpointFile     string
	LegacyPositionFile string

	// CheckpointFlushInterval bounds how often checkpoints are written
	// (TRAEFIK_LOG_DASHBOARD_CHECKPOINT_FLUSH_INTERVAL, default 1s).
	CheckpointFlushInterval time.Duration
	// ShutdownTimeout bounds a graceful stop: open requests end and
	// checkpoints are flushed within it (TRAEFIK_LOG_DASHBOARD_SHUTDOWN_TIMEOUT,
	// default 10s).
	ShutdownTimeout time.Duration

	// Following access logs through rotation. AccessPath may hold several
	// comma-separated files or directories (AccessPaths).
	// FollowPollInterval is how often each file is checked
	// (TRAEFIK_LOG_DASHBOARD_POLL_INTERVAL, default 500ms). FollowDrainTimeout
	// bounds how long a rotated file is read after its path moved on
	// (TRAEFIK_LOG_DASHBOARD_DRAIN_TIMEOUT, default 5s). FollowMaxFiles caps
	// the files followed (TRAEFIK_LOG_DASHBOARD_MAX_FOLLOWED_FILES, default
	// 32). ReadCompressed reads rotated .gz files once each
	// (TRAEFIK_LOG_DASHBOARD_READ_COMPRESSED, default false).
	FollowPollInterval time.Duration
	FollowDrainTimeout time.Duration
	FollowMaxFiles     int
	ReadCompressed     bool

	// HistoryTailRecords is how many recent records a stream that attaches
	// without a resume position sends first, marked historical
	// (TRAEFIK_LOG_DASHBOARD_HISTORY_TAIL_RECORDS, default 5000, 0 to 50000).
	HistoryTailRecords int

	// invalid lists settings whose value could not be read.
	invalid []string

	// Rate limiting
	RateLimitRPM int
}

// Load reads configuration from environment variables.
// It will attempt to load a .env file if present.
func Load() *Config {
	// Load .env file if present (optional)
	if err := godotenv.Load(); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			logger.Log.Println("No .env file found, using system environment variables")
		} else {
			logger.Log.Printf("Warning: error loading .env file: %v", err)
		}
	}

	legacyPositionFile := getEnv("POSITION_FILE", "/data/.position")
	stateDir := getEnv("TRAEFIK_LOG_DASHBOARD_STATE_DIR", filepath.Join(filepath.Dir(legacyPositionFile), "v4", "agent"))

	var invalid []string
	flush := getEnvDuration("TRAEFIK_LOG_DASHBOARD_CHECKPOINT_FLUSH_INTERVAL", time.Second, &invalid)
	shutdown := getEnvDuration("TRAEFIK_LOG_DASHBOARD_SHUTDOWN_TIMEOUT", 10*time.Second, &invalid)
	poll := getEnvDuration("TRAEFIK_LOG_DASHBOARD_POLL_INTERVAL", 500*time.Millisecond, &invalid)
	drain := getEnvDuration("TRAEFIK_LOG_DASHBOARD_DRAIN_TIMEOUT", 5*time.Second, &invalid)
	maxFiles := getEnvIntChecked("TRAEFIK_LOG_DASHBOARD_MAX_FOLLOWED_FILES", 32, &invalid)
	historyTail := getEnvIntChecked("TRAEFIK_LOG_DASHBOARD_HISTORY_TAIL_RECORDS", logs.DefaultHistoryTailRecords, &invalid)
	listen, warnings := ListenAddrFrom(os.Getenv)
	authDisabled := false
	switch v := strings.ToLower(strings.TrimSpace(os.Getenv("TRAEFIK_LOG_DASHBOARD_AUTH_DISABLED"))); v {
	case "", "false":
	case "true":
		authDisabled = true
	default:
		invalid = append(invalid, "TRAEFIK_LOG_DASHBOARD_AUTH_DISABLED")
	}
	trusted, err := ParseTrustedProxies(os.Getenv("TRAEFIK_LOG_DASHBOARD_TRUSTED_PROXIES"))
	if err != nil {
		invalid = append(invalid, "TRAEFIK_LOG_DASHBOARD_TRUSTED_PROXIES")
	}

	return &Config{
		ListenAddr:              listen,
		Warnings:                warnings,
		AccessPath:              getEnv("TRAEFIK_LOG_DASHBOARD_ACCESS_PATH", "/var/log/traefik/access.log"),
		ErrorPath:               getEnv("TRAEFIK_LOG_DASHBOARD_ERROR_PATH", "/var/log/traefik/traefik.log"),
		AuthToken:               getEnv("TRAEFIK_LOG_DASHBOARD_AUTH_TOKEN", ""),
		AuthTokensFile:          getEnv("TRAEFIK_LOG_DASHBOARD_AUTH_TOKENS_FILE", ""),
		AuthDisabled:            authDisabled,
		TrustedProxies:          trusted,
		SystemMonitoring:        getEnvBool("TRAEFIK_LOG_DASHBOARD_SYSTEM_MONITORING", true),
		MonitorInterval:         getEnvInt("TRAEFIK_LOG_DASHBOARD_MONITOR_INTERVAL", 2000),
		DiskPaths:               logs.SplitPaths(os.Getenv(DiskPathsVar)),
		LogFormat:               getEnv("TRAEFIK_LOG_DASHBOARD_LOG_FORMAT", "json"),
		StreamBatchLines:        getEnvInt("TRAEFIK_LOG_DASHBOARD_STREAM_BATCH_LINES", 400),
		StreamFlushIntervalMS:   getEnvInt("TRAEFIK_LOG_DASHBOARD_STREAM_FLUSH_INTERVAL_MS", 500),
		StreamMaxClients:        getEnvInt("TRAEFIK_LOG_DASHBOARD_STREAM_MAX_CLIENTS", 50),
		StreamMaxDurationSec:    getEnvInt("TRAEFIK_LOG_DASHBOARD_STREAM_MAX_DURATION_SEC", 300),
		StreamMaxBytesPerBatch:  getEnvInt("TRAEFIK_LOG_DASHBOARD_STREAM_MAX_BYTES_PER_BATCH", 512*1024),
		StateDir:                stateDir,
		CheckpointFile:          filepath.Join(stateDir, "checkpoints.json"),
		LegacyPositionFile:      legacyPositionFile,
		CheckpointFlushInterval: flush,
		ShutdownTimeout:         shutdown,
		FollowPollInterval:      poll,
		FollowDrainTimeout:      drain,
		FollowMaxFiles:          maxFiles,
		ReadCompressed:          getEnvBool("TRAEFIK_LOG_DASHBOARD_READ_COMPRESSED", false),
		HistoryTailRecords:      historyTail,
		RateLimitRPM:            getEnvInt("RATE_LIMIT_RPM", 300),
		invalid:                 invalid,
	}
}

// DefaultListenAddr is where the agent listens when nothing is set.
const DefaultListenAddr = ":5000"

// ListenAddrVar names the agent's own listen setting. It differs from the
// dashboard's DASHBOARD_LISTEN_ADDR, so one environment file can serve both
// services with distinct ports (#217).
const ListenAddrVar = "TRAEFIK_LOG_DASHBOARD_LISTEN_ADDR"

// ListenAddrFrom reads ListenAddrVar, then the generic PORT, which v3
// shared with the dashboard and which now returns a deprecation warning.
func ListenAddrFrom(getenv func(string) string) (string, []string) {
	if v := getenv(ListenAddrVar); v != "" {
		return v, nil
	}
	if v := getenv("PORT"); v != "" {
		return ":" + v, []string{"PORT is deprecated for the agent and will be removed; set " +
			ListenAddrVar + "=:" + v + " instead. The dashboard reads PORT too, so one environment file " +
			"with PORT gives both services the same port."}
	}
	return DefaultListenAddr, nil
}

// validListenAddr accepts host:port or :port with a port from 0 to 65535.
func validListenAddr(addr string) bool {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	n, err := strconv.Atoi(port)
	return err == nil && n >= 0 && n <= 65535 && strconv.Itoa(n) == port
}

// getEnv retrieves an environment variable or returns a default value
func getEnv(key, defaultValue string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return defaultValue
}

// getEnvBool retrieves a boolean environment variable or returns a default value
func getEnvBool(key string, defaultValue bool) bool {
	value := os.Getenv(key)
	if value == "" {
		return defaultValue
	}
	return value == "true" || value == "1" || value == "yes"
}

// getEnvInt retrieves an integer environment variable or returns a default value
func getEnvInt(key string, defaultValue int) int {
	value := os.Getenv(key)
	if value == "" {
		return defaultValue
	}

	result, err := strconv.Atoi(value)
	if err != nil {
		return defaultValue
	}
	return result
}

// getEnvIntChecked reads an integer. A value that does not parse is
// recorded so Validate can reject it.
func getEnvIntChecked(key string, defaultValue int, invalid *[]string) int {
	value := os.Getenv(key)
	if value == "" {
		return defaultValue
	}
	n, err := strconv.Atoi(value)
	if err != nil {
		*invalid = append(*invalid, key)
		return defaultValue
	}
	return n
}

// AccessPaths returns the access log files and directories of AccessPath, a
// comma-separated list.
func (c *Config) AccessPaths() []string { return logs.SplitPaths(c.AccessPath) }

// ErrorPaths returns the error log files and directories of ErrorPath.
func (c *Config) ErrorPaths() []string { return logs.SplitPaths(c.ErrorPath) }

// DiskPathsVar names the disk paths setting.
const DiskPathsVar = "TRAEFIK_LOG_DASHBOARD_DISK_PATHS"

// MaxDiskPaths bounds how many disk paths the system report measures.
const MaxDiskPaths = 16

// ReportDiskPaths returns the paths the system report measures: DiskPaths
// when set, else the directory of the first access log path and the state
// directory, without duplicates.
func (c *Config) ReportDiskPaths() []string {
	if len(c.DiskPaths) > 0 {
		return c.DiskPaths
	}
	var out []string
	seen := map[string]bool{}
	add := func(p string) {
		if p == "" {
			return
		}
		p = filepath.Clean(p)
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	if paths := c.AccessPaths(); len(paths) > 0 {
		first := paths[0]
		if fi, err := os.Stat(first); err == nil && fi.IsDir() {
			add(first)
		} else {
			add(filepath.Dir(first))
		}
	}
	add(c.StateDir)
	return out
}

// getEnvDuration reads a Go duration such as "1s" or "250ms". A value that
// does not parse is recorded so Validate can reject it.
func getEnvDuration(key string, defaultValue time.Duration, invalid *[]string) time.Duration {
	value := os.Getenv(key)
	if value == "" {
		return defaultValue
	}
	d, err := time.ParseDuration(value)
	if err != nil {
		*invalid = append(*invalid, key)
		return defaultValue
	}
	return d
}

// Validate checks that the configuration has valid values.
func (c *Config) Validate() error {
	if !validListenAddr(c.ListenAddr) {
		if os.Getenv(ListenAddrVar) == "" && os.Getenv("PORT") != "" {
			return fmt.Errorf("PORT must be a port from 0 to 65535, got %q", os.Getenv("PORT"))
		}
		return fmt.Errorf("%s must be host:port or :port, such as :5000, got %q", ListenAddrVar, c.ListenAddr)
	}
	if c.StreamBatchLines <= 0 {
		return fmt.Errorf("StreamBatchLines must be > 0, got %d", c.StreamBatchLines)
	}
	if c.StreamFlushIntervalMS <= 0 {
		return fmt.Errorf("StreamFlushIntervalMS must be > 0, got %d", c.StreamFlushIntervalMS)
	}
	if c.StreamMaxClients <= 0 {
		return fmt.Errorf("StreamMaxClients must be > 0, got %d", c.StreamMaxClients)
	}
	if c.StreamMaxDurationSec <= 0 {
		return fmt.Errorf("StreamMaxDurationSec must be > 0, got %d", c.StreamMaxDurationSec)
	}
	if c.MonitorInterval <= 0 {
		return fmt.Errorf("MonitorInterval must be > 0, got %d", c.MonitorInterval)
	}
	if v := os.Getenv("TRAEFIK_LOG_DASHBOARD_STATE_DIR"); v != "" && !filepath.IsAbs(v) {
		return fmt.Errorf("TRAEFIK_LOG_DASHBOARD_STATE_DIR must be an absolute path, got %q", v)
	}
	if len(c.DiskPaths) > MaxDiskPaths {
		return fmt.Errorf("%s lists %d paths, at most %d are measured", DiskPathsVar, len(c.DiskPaths), MaxDiskPaths)
	}
	for _, p := range c.DiskPaths {
		if !filepath.IsAbs(p) {
			return fmt.Errorf("%s must list absolute paths, got %q", DiskPathsVar, p)
		}
	}
	if len(c.invalid) > 0 {
		switch c.invalid[0] {
		case "TRAEFIK_LOG_DASHBOARD_AUTH_DISABLED":
			return fmt.Errorf("TRAEFIK_LOG_DASHBOARD_AUTH_DISABLED must be true or false")
		case "TRAEFIK_LOG_DASHBOARD_TRUSTED_PROXIES":
			_, err := ParseTrustedProxies(os.Getenv("TRAEFIK_LOG_DASHBOARD_TRUSTED_PROXIES"))
			return fmt.Errorf("TRAEFIK_LOG_DASHBOARD_TRUSTED_PROXIES: %w", err)
		}
		if c.invalid[0] == "TRAEFIK_LOG_DASHBOARD_MAX_FOLLOWED_FILES" || c.invalid[0] == "TRAEFIK_LOG_DASHBOARD_HISTORY_TAIL_RECORDS" {
			return fmt.Errorf("%s must be a whole number", c.invalid[0])
		}
		return fmt.Errorf("%s must be a duration such as 1s or 500ms", c.invalid[0])
	}
	if c.FollowPollInterval < 10*time.Millisecond || c.FollowPollInterval > time.Minute {
		return fmt.Errorf("TRAEFIK_LOG_DASHBOARD_POLL_INTERVAL must be between 10ms and 1m, got %s", c.FollowPollInterval)
	}
	if c.FollowDrainTimeout < 100*time.Millisecond || c.FollowDrainTimeout > 5*time.Minute {
		return fmt.Errorf("TRAEFIK_LOG_DASHBOARD_DRAIN_TIMEOUT must be between 100ms and 5m, got %s", c.FollowDrainTimeout)
	}
	if c.FollowMaxFiles < 1 || c.FollowMaxFiles > 1024 {
		return fmt.Errorf("TRAEFIK_LOG_DASHBOARD_MAX_FOLLOWED_FILES must be between 1 and 1024, got %d", c.FollowMaxFiles)
	}
	if c.HistoryTailRecords < 0 || c.HistoryTailRecords > logs.MaxHistoryTailRecords {
		return fmt.Errorf("TRAEFIK_LOG_DASHBOARD_HISTORY_TAIL_RECORDS must be between 0 and %d, got %d", logs.MaxHistoryTailRecords, c.HistoryTailRecords)
	}
	if c.CheckpointFlushInterval < 10*time.Millisecond || c.CheckpointFlushInterval > time.Minute {
		return fmt.Errorf("TRAEFIK_LOG_DASHBOARD_CHECKPOINT_FLUSH_INTERVAL must be between 10ms and 1m, got %s", c.CheckpointFlushInterval)
	}
	if c.ShutdownTimeout < time.Second || c.ShutdownTimeout > 5*time.Minute {
		return fmt.Errorf("TRAEFIK_LOG_DASHBOARD_SHUTDOWN_TIMEOUT must be between 1s and 5m, got %s", c.ShutdownTimeout)
	}
	if c.AuthTokensFile != "" && !filepath.IsAbs(c.AuthTokensFile) {
		return fmt.Errorf("TRAEFIK_LOG_DASHBOARD_AUTH_TOKENS_FILE must be an absolute path, got %q", c.AuthTokensFile)
	}
	if c.RateLimitRPM < 0 {
		return fmt.Errorf("RateLimitRPM must be >= 0, got %d", c.RateLimitRPM)
	}
	return nil
}

// ParseTrustedProxies reads a comma-separated list of CIDR ranges or single
// addresses.
func ParseTrustedProxies(list string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for item := range strings.SplitSeq(list, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if p, err := netip.ParsePrefix(item); err == nil {
			out = append(out, p.Masked())
			continue
		}
		a, err := netip.ParseAddr(item)
		if err != nil {
			return nil, fmt.Errorf("%q is not an address or CIDR range", item)
		}
		a = a.Unmap()
		out = append(out, netip.PrefixFrom(a, a.BitLen()))
	}
	return out, nil
}
