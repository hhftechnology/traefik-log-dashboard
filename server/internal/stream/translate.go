package stream

import (
	"strconv"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/apitime"
)

// legacyLog is a log event of the v3 agent stream: the agent's TraefikLog
// record (agent/pkg/logs/parse.go), which writes an absent value as 0 or "".
type legacyLog struct {
	Kind                  string    `json:"kind"`
	ClientAddr            string    `json:"ClientAddr"`
	ClientHost            string    `json:"ClientHost"`
	ClientPort            string    `json:"ClientPort"`
	ClientUsername        string    `json:"ClientUsername"`
	DownstreamContentSize int64     `json:"DownstreamContentSize"`
	DownstreamStatus      int64     `json:"DownstreamStatus"`
	Duration              int64     `json:"Duration"`
	OriginContentSize     int64     `json:"OriginContentSize"`
	OriginDuration        int64     `json:"OriginDuration"`
	OriginStatus          int64     `json:"OriginStatus"`
	Overhead              int64     `json:"Overhead"`
	RequestAddr           string    `json:"RequestAddr"`
	RequestContentSize    int64     `json:"RequestContentSize"`
	RequestCount          int64     `json:"RequestCount"`
	RequestHost           string    `json:"RequestHost"`
	RequestMethod         string    `json:"RequestMethod"`
	RequestPath           string    `json:"RequestPath"`
	RequestPort           string    `json:"RequestPort"`
	RequestProtocol       string    `json:"RequestProtocol"`
	RequestScheme         string    `json:"RequestScheme"`
	RetryAttempts         int64     `json:"RetryAttempts"`
	RouterName            string    `json:"RouterName"`
	ServiceAddr           string    `json:"ServiceAddr"`
	ServiceName           string    `json:"ServiceName"`
	ServiceURL            string    `json:"ServiceURL"`
	StartUTC              time.Time `json:"StartUTC"`
	EntryPointName        string    `json:"entryPointName"`
	RequestReferer        string    `json:"RequestReferer"`
	RequestUserAgent      string    `json:"RequestUserAgent"`
	RequestCFConnectingIP string    `json:"request_CF-Connecting-IP"`
	RequestXForwardedFor  string    `json:"request_X-Forwarded-For"`
	RequestXRealIP        string    `json:"request_X-Real-IP"`
	DownstreamContentType string    `json:"downstream_Content-Type"`
	Level                 string    `json:"level"`
}

// isAccess reports whether the event is a request. The agent also sends
// Traefik's own log lines found in the access log, marked kind "error";
// older agents send no kind.
func (l *legacyLog) isAccess() bool { return l.Kind == "" || l.Kind == "access" }

// logRecord is the contract's LogRecord. Every field is present; nil is
// written as null.
type logRecord struct {
	Format                 string        `json:"format"`
	Timestamp              *apitime.Time `json:"timestamp"`
	ClientHost             *string       `json:"clientHost"`
	ClientAddr             *string       `json:"clientAddr"`
	ClientPort             *int64        `json:"clientPort"`
	ClientUsername         *string       `json:"clientUsername"`
	RequestMethod          *string       `json:"requestMethod"`
	RequestScheme          *string       `json:"requestScheme"`
	RequestProtocol        *string       `json:"requestProtocol"`
	RequestHost            *string       `json:"requestHost"`
	RequestPort            *int64        `json:"requestPort"`
	RequestAddr            *string       `json:"requestAddr"`
	RequestPath            *string       `json:"requestPath"`
	DownstreamStatus       *int64        `json:"downstreamStatus"`
	OriginStatus           *int64        `json:"originStatus"`
	DurationMs             *int64        `json:"durationMs"`
	OriginDurationMs       *int64        `json:"originDurationMs"`
	OverheadMs             *int64        `json:"overheadMs"`
	RequestContentBytes    *int64        `json:"requestContentBytes"`
	OriginContentBytes     *int64        `json:"originContentBytes"`
	DownstreamContentBytes *int64        `json:"downstreamContentBytes"`
	RequestCount           *int64        `json:"requestCount"`
	RetryAttempts          *int64        `json:"retryAttempts"`
	EntryPointName         *string       `json:"entryPointName"`
	RouterName             *string       `json:"routerName"`
	ServiceName            *string       `json:"serviceName"`
	ServiceURL             *string       `json:"serviceUrl"`
	ServiceAddr            *string       `json:"serviceAddr"`
	Headers                logHeaders    `json:"headers"`
}

type logHeaders struct {
	Request    map[string]string `json:"request"`
	Origin     map[string]string `json:"origin"`
	Downstream map[string]string `json:"downstream"`
}

// toRecord turns a legacy record into the contract's. The legacy agent
// writes an absent value as "" or 0, so:
//   - an empty string is null, and so is "-" for the user name, Traefik's
//     mark for none;
//   - a port that is not a number from 1 to 65535 is null;
//   - the format is json when the line carried a JSON-only field (level,
//     ClientAddr or ClientPort), else common: the legacy record does not say,
//     and common and generic_clf cannot be told apart;
//   - for json, numbers are kept as sent, 0 included, because Traefik's JSON
//     always writes them; for common, the fields that format does not carry
//     are null;
//   - a negative number or a status outside 0 to 999 is null.
func (l *legacyLog) toRecord() logRecord {
	isJSON := l.Level != "" || l.ClientAddr != "" || l.ClientPort != ""
	r := logRecord{
		Format:                 "common",
		ClientHost:             text(l.ClientHost),
		ClientAddr:             text(l.ClientAddr),
		ClientPort:             port(l.ClientPort),
		ClientUsername:         text(l.ClientUsername),
		RequestMethod:          text(l.RequestMethod),
		RequestScheme:          text(l.RequestScheme),
		RequestProtocol:        text(l.RequestProtocol),
		RequestHost:            text(l.RequestHost),
		RequestPort:            port(l.RequestPort),
		RequestAddr:            text(l.RequestAddr),
		RequestPath:            text(l.RequestPath),
		DownstreamStatus:       status(l.DownstreamStatus),
		DurationMs:             millis(l.Duration),
		DownstreamContentBytes: count(l.DownstreamContentSize),
		RequestCount:           count(l.RequestCount),
		EntryPointName:         text(l.EntryPointName),
		RouterName:             text(l.RouterName),
		ServiceName:            text(l.ServiceName),
		ServiceURL:             text(l.ServiceURL),
		ServiceAddr:            text(l.ServiceAddr),
		Headers: logHeaders{
			Request:    map[string]string{},
			Origin:     map[string]string{},
			Downstream: map[string]string{},
		},
	}
	if r.ClientUsername != nil && *r.ClientUsername == "-" {
		r.ClientUsername = nil
	}
	if !l.StartUTC.IsZero() && l.StartUTC.Year() > 0 && l.StartUTC.Year() <= 9999 {
		t := apitime.New(l.StartUTC.UTC().Truncate(time.Millisecond))
		r.Timestamp = &t
	}
	if isJSON {
		r.Format = "json"
		r.OriginStatus = status(l.OriginStatus)
		r.OriginDurationMs = millis(l.OriginDuration)
		r.OverheadMs = millis(l.Overhead)
		r.RequestContentBytes = count(l.RequestContentSize)
		r.OriginContentBytes = count(l.OriginContentSize)
		r.RetryAttempts = count(l.RetryAttempts)
	}
	setHeader(r.Headers.Request, "User-Agent", l.RequestUserAgent)
	setHeader(r.Headers.Request, "Referer", l.RequestReferer)
	setHeader(r.Headers.Request, "CF-Connecting-IP", l.RequestCFConnectingIP)
	setHeader(r.Headers.Request, "X-Forwarded-For", l.RequestXForwardedFor)
	setHeader(r.Headers.Request, "X-Real-IP", l.RequestXRealIP)
	setHeader(r.Headers.Downstream, "Content-Type", l.DownstreamContentType)
	return r
}

func text(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func port(s string) *int64 {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 1 || n > 65535 {
		return nil
	}
	return &n
}

func status(n int64) *int64 {
	if n < 0 || n > 999 {
		return nil
	}
	return &n
}

func count(n int64) *int64 {
	if n < 0 {
		return nil
	}
	return &n
}

// millis turns Traefik's nanoseconds into whole milliseconds, truncated.
func millis(ns int64) *int64 {
	if ns < 0 {
		return nil
	}
	ms := ns / int64(time.Millisecond)
	return &ms
}

func setHeader(m map[string]string, name, value string) {
	if value != "" {
		m[name] = value
	}
}
