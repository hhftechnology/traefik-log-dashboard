package logs

import (
	"context"
	"net/url"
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

	// ID is the record's identity from the agent (the contract's
	// AccessLogRecord id); empty for demo and file records.
	ID string `json:"-"`
	// DurationMissing and StatusMissing mark a record that carries no
	// duration or no status, so neither is counted or shown as 0.
	DurationMissing bool `json:"-"`
	StatusMissing   bool `json:"-"`
}

// ErrorRecord is one of Traefik's own log records (the contract's
// ErrorLogRecord): when, how severe, what and which component.
type ErrorRecord struct {
	Time    string // RFC 3339
	Level   string // debug, info, warn, error, fatal, panic or unknown
	Message string
	Source  string // "" when unknown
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
