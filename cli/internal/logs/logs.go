package logs

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"
)

// Getter fetches one agent route. agentclient.Client implements it: it
// holds the agent address and credentials and bounds each request.
type Getter interface {
	Get(ctx context.Context, path string, query url.Values) ([]byte, error)
}

// TraefikLog represents a single Traefik access log entry
type TraefikLog struct {
	ClientAddr            string `json:"ClientAddr"`
	ClientHost            string `json:"ClientHost"`
	ClientPort            string `json:"ClientPort"`
	ClientUsername        string `json:"ClientUsername"`
	DownstreamContentSize int    `json:"DownstreamContentSize"`
	DownstreamStatus      int    `json:"DownstreamStatus"`
	Duration              int64  `json:"Duration"`
	OriginContentSize     int    `json:"OriginContentSize"`
	OriginDuration        int64  `json:"OriginDuration"`
	OriginStatus          int    `json:"OriginStatus"`
	Overhead              int64  `json:"Overhead"`
	RequestAddr           string `json:"RequestAddr"`
	RequestContentSize    int    `json:"RequestContentSize"`
	RequestCount          int    `json:"RequestCount"`
	RequestHost           string `json:"RequestHost"`
	RequestMethod         string `json:"RequestMethod"`
	RequestPath           string `json:"RequestPath"`
	RequestPort           string `json:"RequestPort"`
	RequestProtocol       string `json:"RequestProtocol"`
	RequestScheme         string `json:"RequestScheme"`
	RetryAttempts         int    `json:"RetryAttempts"`
	RouterName            string `json:"RouterName"`
	ServiceAddr           string `json:"ServiceAddr"`
	ServiceName           string `json:"ServiceName"`
	ServiceURL            string `json:"ServiceURL"`
	StartLocal            string `json:"StartLocal"`
	StartUTC              string `json:"StartUTC"`
	EntryPointName        string `json:"entryPointName"`
	RequestReferer        string `json:"request_Referer"`
	RequestUserAgent      string `json:"request_User_Agent"`
}

// SystemStats represents system resource statistics
type SystemStats struct {
	CPU    CPUStats    `json:"cpu"`
	Memory MemoryStats `json:"memory"`
	Disk   DiskStats   `json:"disk"`
}

// CPUStats represents CPU usage statistics
type CPUStats struct {
	UsagePercent float64 `json:"usagePercent"`
	Cores        int     `json:"cores"`
}

// MemoryStats represents memory usage statistics
type MemoryStats struct {
	Total       uint64  `json:"total"`
	Available   uint64  `json:"available"`
	Used        uint64  `json:"used"`
	UsedPercent float64 `json:"usedPercent"`
	Free        uint64  `json:"free"`
}

// DiskStats represents disk usage statistics
type DiskStats struct {
	Total       uint64  `json:"total"`
	Used        uint64  `json:"used"`
	Free        uint64  `json:"free"`
	UsedPercent float64 `json:"usedPercent"`
}

// FetchAccessLogs fetches access logs from the agent. The provided context
// controls cancellation and deadline propagation for the underlying request.
func FetchAccessLogs(ctx context.Context, agent Getter, maxLogs int) ([]TraefikLog, error) {
	return fetchLogs(ctx, agent, "/api/logs/access", maxLogs)
}

// FetchErrorLogs fetches error logs from the agent. The provided context
// controls cancellation and deadline propagation for the underlying request.
func FetchErrorLogs(ctx context.Context, agent Getter, maxLogs int) ([]TraefikLog, error) {
	return fetchLogs(ctx, agent, "/api/logs/error", maxLogs)
}

func fetchLogs(ctx context.Context, agent Getter, path string, maxLogs int) ([]TraefikLog, error) {
	body, err := agent.Get(ctx, path, url.Values{"lines": {strconv.Itoa(maxLogs)}})
	if err != nil {
		return nil, err
	}

	var result struct {
		Logs []TraefikLog `json:"logs"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, err
	}

	// Logs are already parsed by the backend
	var logs []TraefikLog
	logs = append(logs, result.Logs...)
	return logs, nil
}

// FetchSystemStats fetches system statistics from the agent. The provided
// context controls cancellation and deadline propagation for the underlying
// request.
func FetchSystemStats(ctx context.Context, agent Getter) (*SystemStats, error) {
	body, err := agent.Get(ctx, "/api/system/resources", nil)
	if err != nil {
		return nil, err
	}

	var stats SystemStats
	if err := json.Unmarshal(body, &stats); err != nil {
		return nil, err
	}

	return &stats, nil
}
