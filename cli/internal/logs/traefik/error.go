package traefik

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/hhftechnology/traefik-log-dashboard/cli/internal/logs"
)

// ErrorLog represents a parsed error log entry
type ErrorLog struct {
	Timestamp string
	Level     string
	Message   string
}

// Error log pattern for Traefik
var errorPattern = regexp.MustCompile(`^(\S+)\s+(\S+)\s+(.+)$`)

// ParseErrorLog parses a Traefik error log line
func ParseErrorLog(logLine string) (*ErrorLog, error) {
	if logLine == "" {
		return nil, nil
	}

	// Traefik's JSON log format: {"level":"error","time":"...","message":"..."}
	if strings.HasPrefix(strings.TrimSpace(logLine), "{") {
		var j struct {
			Level   string `json:"level"`
			Time    string `json:"time"`
			Message string `json:"message"`
			Msg     string `json:"msg"`
		}
		if err := json.Unmarshal([]byte(logLine), &j); err == nil && (j.Level != "" || j.Message != "" || j.Msg != "") {
			if j.Message == "" {
				j.Message = j.Msg
			}
			return &ErrorLog{Timestamp: j.Time, Level: strings.ToLower(j.Level), Message: j.Message}, nil
		}
	}

	// Try to extract timestamp, level, and message
	matches := errorPattern.FindStringSubmatch(logLine)
	if matches == nil {
		// Return as-is if pattern doesn't match
		return &ErrorLog{
			Timestamp: "",
			Level:     "unknown",
			Message:   logLine,
		}, nil
	}

	timestamp := matches[1]
	level := strings.ToLower(matches[2])
	message := matches[3]

	return &ErrorLog{
		Timestamp: timestamp,
		Level:     level,
		Message:   message,
	}, nil
}

// GetLogLevel returns the severity level of the error
func (e *ErrorLog) GetLogLevel() string {
	level := strings.ToLower(e.Level)

	if strings.Contains(level, "error") {
		return "error"
	} else if strings.Contains(level, "warn") {
		return "warning"
	} else if strings.Contains(level, "info") {
		return "info"
	} else if strings.Contains(level, "debug") {
		return "debug"
	}

	return "unknown"
}

// contractLevels maps the level names GetLogLevel returns, and Traefik's
// short ones, to the contract's levels.
var contractLevels = map[string]string{
	"debug": "debug", "dbg": "debug", "trc": "debug", "trace": "debug",
	"info": "info", "inf": "info",
	"warning": "warn", "warn": "warn", "wrn": "warn",
	"error": "error", "err": "error",
	"fatal": "fatal", "ftl": "fatal",
	"panic": "panic",
}

// ReadErrorLog reads at most max records from the end of Traefik's own log
// at path, oldest first, read only.
func ReadErrorLog(path string, max int) ([]logs.ErrorRecord, error) {
	lines, err := tailLines(path, max)
	if err != nil {
		return nil, err
	}
	out := make([]logs.ErrorRecord, 0, len(lines))
	for _, line := range lines {
		e, err := ParseErrorLog(line)
		if err != nil || e == nil {
			continue
		}
		level, ok := contractLevels[strings.ToLower(e.Level)]
		if !ok {
			level = contractLevels[e.GetLogLevel()]
		}
		if level == "" {
			level = "unknown"
		}
		out = append(out, logs.ErrorRecord{Time: e.Timestamp, Level: level, Message: e.Message})
	}
	return out, nil
}
