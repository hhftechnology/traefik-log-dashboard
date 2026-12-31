package config

import (
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/cli/internal/env"
)

// Config holds the application configuration
type Config struct {
	// Agent configuration
	AgentURL string
	// AuthToken is the agent token, from AGENT_TOKEN or read from
	// TokenFile by ReadSecrets. It is never taken from the command line.
	AuthToken string
	TokenFile string
	// ProxyUser and the password in ProxyPasswordFile are the Basic Auth
	// credentials of a proxy in front of the agent, kept apart from the
	// agent token.
	ProxyUser         string
	ProxyPasswordFile string
	ProxyPassword     string
	// RequestTimeout bounds each request to the agent. It must be shorter
	// than RefreshInterval.
	RequestTimeout time.Duration

	// Log paths
	AccessLogPath string
	ErrorLogPath  string

	// Display settings
	RefreshInterval time.Duration
	MaxLogs         int

	// Feature flags
	DemoMode         bool
	SystemMonitoring bool
	// FileMode reads AccessLogPath (and ErrorLogPath when ErrorLogSet) from
	// disk instead of asking the agent. --file turns it on.
	FileMode    bool
	ErrorLogSet bool
}

// Load creates a new Config with values from environment or defaults
func Load() (*Config, error) {
	cfg := &Config{
		AgentURL:          env.GetEnv("AGENT_URL", "http://localhost:5000"),
		AuthToken:         env.GetEnv("AGENT_TOKEN", ""),
		TokenFile:         env.GetEnv("AGENT_TOKEN_FILE", ""),
		ProxyUser:         env.GetEnv("AGENT_PROXY_USER", ""),
		ProxyPasswordFile: env.GetEnv("AGENT_PROXY_PASSWORD_FILE", ""),
		AccessLogPath:     env.GetEnv("ACCESS_LOG_PATH", "/var/log/traefik/access.log"),
		ErrorLogPath:      env.GetEnv("ERROR_LOG_PATH", "/var/log/traefik/traefik.log"),
		RefreshInterval:   parseDuration(env.GetEnv("REFRESH_INTERVAL", "2s")),
		MaxLogs:           parseInt(env.GetEnv("MAX_LOGS", "1000")),
		DemoMode:          parseBool(env.GetEnv("DEMO_MODE", "false")),
		SystemMonitoring:  parseBool(env.GetEnv("SYSTEM_MONITORING", "true")),
	}

	// File mode reads the error log only when ERROR_LOG_PATH names one.
	cfg.ErrorLogSet = os.Getenv("ERROR_LOG_PATH") != ""

	if v := env.GetEnv("REQUEST_TIMEOUT", ""); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return cfg, fmt.Errorf("REQUEST_TIMEOUT %q is not a duration such as 5s", v)
		}
		cfg.RequestTimeout = d
	} else {
		cfg.RequestTimeout = DefaultRequestTimeout(cfg.RefreshInterval)
	}

	return cfg, cfg.Validate()
}

// DefaultRequestTimeout is 5s, or three quarters of the refresh interval
// when that is shorter, so a request ends before the next poll is due.
func DefaultRequestTimeout(refresh time.Duration) time.Duration {
	return min(5*time.Second, refresh*3/4)
}

// Validate checks if the configuration is valid
func (c *Config) Validate() error {
	if c.AgentURL == "" {
		return fmt.Errorf("agent URL cannot be empty")
	}

	if c.RefreshInterval < time.Second {
		return fmt.Errorf("refresh interval must be at least 1 second")
	}

	if c.MaxLogs < 1 {
		return fmt.Errorf("max logs must be at least 1")
	}

	if c.RequestTimeout <= 0 || c.RequestTimeout >= c.RefreshInterval {
		return fmt.Errorf("request timeout (%s) must be above zero and below the refresh interval (%s)", c.RequestTimeout, c.RefreshInterval)
	}

	if c.AuthToken != "" && c.TokenFile != "" {
		return errors.New("set AGENT_TOKEN or a token file (AGENT_TOKEN_FILE, --token-file), not both")
	}

	if (c.ProxyUser == "") != (c.ProxyPasswordFile == "" && c.ProxyPassword == "") {
		return errors.New("set both AGENT_PROXY_USER and AGENT_PROXY_PASSWORD_FILE, or neither")
	}

	return nil
}

// maxSecretBytes matches the longest secret the agent accepts.
const maxSecretBytes = 1024

// ReadSecrets reads the token file and the proxy password file, if set.
// Call it after Validate.
func (c *Config) ReadSecrets() error {
	if c.TokenFile != "" {
		token, err := readSecretFile(c.TokenFile)
		if err != nil {
			return fmt.Errorf("token file: %w", err)
		}
		c.AuthToken = token
	}
	if c.ProxyPasswordFile != "" {
		pw, err := readSecretFile(c.ProxyPasswordFile)
		if err != nil {
			return fmt.Errorf("proxy password file: %w", err)
		}
		c.ProxyPassword = pw
	}
	return nil
}

// readSecretFile reads one secret from path. On Unix a file that group or
// others can read is refused. Errors name the path, never the content.
func readSecretFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", path)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o044 != 0 {
		return "", fmt.Errorf("%s can be read by group or others (mode %04o); run chmod 600 %s", path, info.Mode().Perm(), path)
	}
	b, err := io.ReadAll(io.LimitReader(f, maxSecretBytes+1))
	if err != nil {
		return "", err
	}
	if len(b) > maxSecretBytes {
		return "", fmt.Errorf("%s is longer than %d bytes", path, maxSecretBytes)
	}
	secret := strings.TrimSpace(string(b))
	if secret == "" {
		return "", fmt.Errorf("%s is empty", path)
	}
	return secret, nil
}

// parseDuration parses a duration string, returns 2s if invalid
func parseDuration(s string) time.Duration {
	d, err := time.ParseDuration(s)
	if err != nil {
		return 2 * time.Second
	}
	return d
}

// parseInt parses an int string, returns default if invalid
func parseInt(s string) int {
	i, err := strconv.Atoi(s)
	if err != nil {
		return 1000
	}
	return i
}

// parseBool parses a bool string
func parseBool(s string) bool {
	b, _ := strconv.ParseBool(s)
	return b
}
