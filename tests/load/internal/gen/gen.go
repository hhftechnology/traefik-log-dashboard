// Package gen builds deterministic, numbered Traefik access log records for
// load runs. A record is a pure function of (seed, agent, seq): the same
// configuration gives byte-identical files on every run and machine. Event
// time comes from the schedule, never the wall clock.
//
// Every record carries a request ID, <run>-a<agent:03d>-<seq:012d>, in its
// request path (the agent keeps the path; it keeps no request header) and,
// in JSON lines, in request_X-Request-Id. Only documentation address ranges
// are used (192.0.2.0/24, 198.51.100.0/24, 203.0.113.0/24, 2001:db8::/32).
package gen

import (
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"strconv"
	"time"
)

// Record kinds, as the ledger writes them.
const (
	KindValid   = "valid"
	KindInvalid = "invalid"
	KindMarker  = "marker"
)

// Formats.
const (
	FormatJSON = "json"
	FormatCLF  = "clf"
)

// Config describes one run. The zero values of the optional fields take the
// defaults in Normalize.
type Config struct {
	Seed     uint64
	RunID    string
	Agents   int
	RPS      float64 // total across agents
	Duration time.Duration
	// Distribution is "even" or "skewed" (agent 0 takes half the total).
	Distribution string
	// Format is "alternate" (even agents JSON, odd agents CLF), "mixed"
	// (70 percent JSON per record), "json" or "clf".
	Format   string
	Services int
	Start    time.Time
	// MarkerEvery is the latency marker interval per agent.
	MarkerEvery time.Duration
	// Fractions in records per thousand.
	LatePermille    int
	InvalidPermille int
	SlowPermille    int
	// LateBy is how far behind the schedule a late event's time is.
	LateBy time.Duration
}

// DefaultStart is the event time of seq 0 unless a run sets its own.
var DefaultStart = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// Normalize fills defaults and checks the configuration.
func (c *Config) Normalize() error {
	if c.Agents <= 0 {
		return errors.New("agents must be positive")
	}
	if c.RPS <= 0 || math.IsInf(c.RPS, 0) || math.IsNaN(c.RPS) {
		return errors.New("rps must be positive")
	}
	if c.Duration <= 0 {
		return errors.New("duration must be positive")
	}
	if c.RunID == "" {
		c.RunID = "r" + strconv.FormatUint(c.Seed, 10)
	}
	for _, r := range c.RunID {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') {
			return fmt.Errorf("run ID %q may hold only a-z and 0-9", c.RunID)
		}
	}
	switch c.Distribution {
	case "":
		c.Distribution = "even"
	case "even":
	case "skewed":
		if c.Agents < 2 {
			return errors.New("the skewed distribution needs at least 2 agents")
		}
	default:
		return fmt.Errorf("unknown distribution %q", c.Distribution)
	}
	switch c.Format {
	case "":
		c.Format = "alternate"
	case "alternate", "mixed", FormatJSON, FormatCLF:
	default:
		return fmt.Errorf("unknown format %q", c.Format)
	}
	if c.Services <= 0 {
		c.Services = 24
	}
	if c.Start.IsZero() {
		c.Start = DefaultStart
	}
	c.Start = c.Start.UTC()
	if c.MarkerEvery <= 0 {
		c.MarkerEvery = time.Second
	}
	if c.LateBy <= 0 {
		c.LateBy = 30 * time.Second
	}
	for _, p := range []*int{&c.LatePermille, &c.InvalidPermille, &c.SlowPermille} {
		if *p < 0 || *p > 1000 {
			return errors.New("permille values must be 0 to 1000")
		}
	}
	return nil
}

// AgentRate is agent a's records per second.
func (c *Config) AgentRate(a int) float64 {
	if c.Distribution == "skewed" {
		if a == 0 {
			return c.RPS / 2
		}
		return c.RPS / 2 / float64(c.Agents-1)
	}
	return c.RPS / float64(c.Agents)
}

// AgentRecords is how many records agent a writes in the run.
func (c *Config) AgentRecords(a int) uint64 {
	return uint64(c.AgentRate(a) * c.Duration.Seconds())
}

func (c *Config) period(a int) time.Duration {
	return time.Duration(float64(time.Second) / c.AgentRate(a))
}

// markerSeqs is the record spacing of markers for agent a: about one per
// MarkerEvery.
func (c *Config) markerSeqs(a int) uint64 {
	return max(1, uint64(math.Round(c.MarkerEvery.Seconds()*c.AgentRate(a))))
}

// Event is one generated record.
type Event struct {
	Agent     int
	Seq       uint64
	RequestID string
	Kind      string
	Format    string
	EventTime time.Time
	Late      bool
	Service   string
	Status    int
	Bytes     int64
	// Line is the complete log line, newline included.
	Line []byte
}

// RequestID is the identity of record (agent, seq) in a run.
func RequestID(run string, agent int, seq uint64) string {
	return fmt.Sprintf("%s-a%03d-%012d", run, agent, seq)
}

// Record returns record seq (from 1) of agent a. The configuration must be
// normalised. buf is reused for the line when it has room.
func (c *Config) Record(a int, seq uint64, buf []byte) Event {
	rng := rand.New(rand.NewPCG(c.Seed, uint64(a)<<40|seq))
	period := c.period(a)
	at := c.Start.Add(time.Duration(seq)*period + time.Duration(rng.Int64N(int64(max(period, 1)))))
	ev := Event{Agent: a, Seq: seq, RequestID: RequestID(c.RunID, a, seq), Kind: KindValid}

	switch c.Format {
	case "alternate":
		ev.Format = FormatJSON
		if a%2 == 1 {
			ev.Format = FormatCLF
		}
	case "mixed":
		ev.Format = FormatJSON
		if rng.IntN(10) >= 7 {
			ev.Format = FormatCLF
		}
	default:
		ev.Format = c.Format
	}

	switch {
	case seq%c.markerSeqs(a) == 0:
		ev.Kind = KindMarker
	case rng.IntN(1000) < c.InvalidPermille:
		ev.Kind = KindInvalid
	case rng.IntN(1000) < c.LatePermille:
		ev.Late = true
		at = at.Add(-c.LateBy)
	}
	if ev.Format == FormatCLF {
		at = at.Truncate(time.Second) // CLF keeps whole seconds
	}
	ev.EventTime = at

	f := c.fields(rng, &ev)
	line := buf[:0]
	if ev.Format == FormatJSON {
		line = appendJSON(line, &f)
	} else {
		line = appendCLF(line, &f)
	}
	if ev.Kind == KindInvalid {
		line = corrupt(rng, line)
		ev.Service, ev.Status, ev.Bytes = "", 0, 0
	}
	ev.Line = append(line, '\n')
	return ev
}

// fields is one request, before formatting.
type fields struct {
	ev                         *Event
	clientHost, clientAddr     string
	clientPort                 int
	method, path               string
	host, requestAddr          string
	port                       string
	router, service, serviceIP string
	status                     int
	duration                   time.Duration
	redacted                   bool
}

var methods = []string{"GET", "GET", "GET", "GET", "GET", "GET", "POST", "POST", "PUT", "DELETE", "HEAD", "OPTIONS"}

func (c *Config) fields(rng *rand.Rand, ev *Event) fields {
	f := fields{ev: ev}
	f.clientHost = clientIP(rng)
	f.clientPort = 1024 + rng.IntN(64511)
	if isV6(f.clientHost) {
		f.clientAddr = "[" + f.clientHost + "]:" + strconv.Itoa(f.clientPort)
	} else {
		f.clientAddr = f.clientHost + ":" + strconv.Itoa(f.clientPort)
	}
	f.method = methods[rng.IntN(len(methods))]
	f.path = "/load/" + ev.RequestID
	if ev.Kind == KindMarker {
		f.path = "/load/marker/" + ev.RequestID
	}
	// Services follow a skewed popularity: the first few take most traffic.
	u := rng.Float64()
	svc := int(u * u * float64(c.Services))
	f.router = fmt.Sprintf("rt-%02d@file", svc)
	f.service = fmt.Sprintf("svc-%02d@file", svc)
	f.serviceIP = "192.0.2." + strconv.Itoa(100+svc%100)
	f.port = "443"
	if rng.IntN(100) < 3 {
		f.host = "[2001:db8::" + strconv.FormatInt(int64(10+svc%200), 16) + "]"
	} else {
		f.host = fmt.Sprintf("app-%02d.example.test", svc)
	}
	f.requestAddr = f.host + ":" + f.port
	f.status = status(rng)
	if rng.IntN(1000) < c.SlowPermille {
		f.duration = 5*time.Second + time.Duration(rng.Int64N(int64(7*time.Second)))
	} else {
		ms := 25 + 15*rng.NormFloat64()
		f.duration = time.Duration(max(ms, 0.2) * float64(time.Millisecond))
	}
	f.redacted = rng.IntN(100) < 5
	ev.Service, ev.Status = f.service, f.status
	if f.status != 0 && f.status != 304 && f.method != "HEAD" {
		ev.Bytes = min(int64(200+rng.ExpFloat64()*4000), 1<<20)
	}
	return f
}

func status(rng *rand.Rand) int {
	n := rng.IntN(1000)
	switch {
	case n < 5:
		return 0 // client went away
	case n < 800:
		return []int{200, 200, 200, 201, 204}[rng.IntN(5)]
	case n < 870:
		return []int{301, 302, 304, 307, 308}[rng.IntN(5)]
	case n < 950:
		return []int{400, 401, 403, 404, 404, 429}[rng.IntN(6)]
	default:
		return []int{500, 502, 503, 504}[rng.IntN(4)]
	}
}

// hotIPs are the repeated clients that take 40 percent of traffic.
var hotIPs = []string{
	"192.0.2.10", "192.0.2.11", "198.51.100.7", "203.0.113.42",
	"2001:db8::1", "2001:db8:8c53:9c00:bd88:4066:d542:83bd", "203.0.113.200", "198.51.100.250",
}

func clientIP(rng *rand.Rand) string {
	if rng.IntN(100) < 40 {
		return hotIPs[rng.IntN(len(hotIPs))]
	}
	if rng.IntN(100) < 35 {
		// Long-form IPv6 in the documentation prefix.
		return fmt.Sprintf("2001:db8:%x:%x:%x:%x:%x:%x", rng.IntN(0x10000), rng.IntN(0x10000),
			rng.IntN(0x10000), rng.IntN(0x10000), rng.IntN(0x10000), 1+rng.IntN(0xffff))
	}
	nets := []string{"192.0.2.", "198.51.100.", "203.0.113."}
	return nets[rng.IntN(3)] + strconv.Itoa(1+rng.IntN(254))
}

func isV6(ip string) bool {
	for i := range len(ip) {
		if ip[i] == ':' {
			return true
		}
	}
	return false
}

// appendJSON writes the line with keys in the order Traefik's JSON
// formatter uses (sorted).
func appendJSON(b []byte, f *fields) []byte {
	ev := f.ev
	start := ev.EventTime
	origin := time.Duration(float64(f.duration) * 0.8)
	str := func(b []byte, k, v string) []byte {
		b = append(b, '"')
		b = append(b, k...)
		b = append(b, "\":"...)
		b = strconv.AppendQuote(b, v)
		return append(b, ',')
	}
	num := func(b []byte, k string, v int64) []byte {
		b = append(b, '"')
		b = append(b, k...)
		b = append(b, "\":"...)
		b = strconv.AppendInt(b, v, 10)
		return append(b, ',')
	}
	b = append(b, '{')
	b = str(b, "ClientAddr", f.clientAddr)
	b = str(b, "ClientHost", f.clientHost)
	b = str(b, "ClientPort", strconv.Itoa(f.clientPort))
	b = str(b, "ClientUsername", "-")
	b = num(b, "DownstreamContentSize", ev.Bytes)
	b = num(b, "DownstreamStatus", int64(f.status))
	b = num(b, "Duration", int64(f.duration))
	b = num(b, "OriginContentSize", ev.Bytes)
	b = num(b, "OriginDuration", int64(origin))
	b = num(b, "OriginStatus", int64(f.status))
	b = num(b, "Overhead", int64(f.duration-origin))
	b = str(b, "RequestAddr", f.requestAddr)
	b = num(b, "RequestContentSize", 0)
	b = num(b, "RequestCount", int64(ev.Seq))
	b = str(b, "RequestHost", f.host)
	b = str(b, "RequestMethod", f.method)
	b = str(b, "RequestPath", f.path)
	b = str(b, "RequestPort", f.port)
	b = str(b, "RequestProtocol", "HTTP/1.1")
	b = str(b, "RequestScheme", "https")
	b = num(b, "RetryAttempts", 0)
	b = str(b, "RouterName", f.router)
	b = str(b, "ServiceAddr", f.serviceIP+":80")
	b = str(b, "ServiceName", f.service)
	b = str(b, "ServiceURL", "http://"+f.serviceIP+":80")
	b = str(b, "StartLocal", start.Format(time.RFC3339Nano))
	b = str(b, "StartUTC", start.Format(time.RFC3339Nano))
	b = str(b, "entryPointName", "websecure")
	b = str(b, "level", "info")
	b = str(b, "msg", "")
	if f.redacted {
		b = str(b, "request_Authorization", "REDACTED")
		b = str(b, "request_Cookie", "REDACTED")
		b = str(b, "request_User-Agent", "REDACTED")
	} else {
		b = str(b, "request_User-Agent", "loadgen/1")
	}
	b = str(b, "request_X-Request-Id", ev.RequestID)
	b = append(b, "\"time\":"...)
	b = strconv.AppendQuote(b, start.Truncate(time.Second).Format(time.RFC3339))
	return append(b, '}')
}

// appendCLF writes Traefik's common log format line.
func appendCLF(b []byte, f *fields) []byte {
	ev := f.ev
	host := f.clientHost
	if isV6(host) && f.clientPort%10 == 0 {
		host = f.clientAddr // Traefik keeps the bracketed address with port
	}
	ua := "loadgen/1"
	if f.redacted {
		ua = "-"
	}
	b = append(b, host...)
	b = append(b, " - - ["...)
	b = ev.EventTime.AppendFormat(b, "02/Jan/2006:15:04:05 -0700")
	b = append(b, "] \""...)
	b = append(b, f.method...)
	b = append(b, ' ')
	b = append(b, f.path...)
	b = append(b, " HTTP/1.1\" "...)
	b = strconv.AppendInt(b, int64(f.status), 10)
	b = append(b, ' ')
	b = strconv.AppendInt(b, ev.Bytes, 10)
	b = append(b, " \"-\" \""...)
	b = append(b, ua...)
	b = append(b, "\" "...)
	b = strconv.AppendUint(b, ev.Seq, 10)
	b = append(b, " \""...)
	b = append(b, f.router...)
	b = append(b, "\" \"http://"...)
	b = append(b, f.serviceIP...)
	b = append(b, ":80\" "...)
	b = strconv.AppendInt(b, f.duration.Milliseconds(), 10)
	return append(b, "ms"...)
}

// overLong is past the agent's 64 KiB line limit.
const overLong = 70_000

// corrupt turns a good line into one of three invalid kinds: cut short,
// binary noise, or over-long. The result never holds a newline.
func corrupt(rng *rand.Rand, line []byte) []byte {
	switch n := rng.IntN(10); {
	case n < 6:
		return line[:len(line)/2]
	case n < 9:
		line = line[:0]
		for range 40 + rng.IntN(200) {
			c := byte(rng.IntN(256))
			if c == '\n' || c == '\r' {
				c = 0xff
			}
			line = append(line, c)
		}
		return line
	default:
		for len(line) < overLong {
			line = append(line, 'x')
		}
		return line
	}
}
