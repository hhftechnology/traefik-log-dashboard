package analytics

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strconv"
)

// Status groups of Summary.Status.
const (
	StatusOther = iota // no status, 0, or outside 100–599
	Status1xx
	Status2xx
	Status3xx
	Status4xx
	Status5xx
	statusGroups
)

// StatusGroup returns the group of a downstream status.
func StatusGroup(status int64, ok bool) int {
	if !ok || status < 100 || status > 599 {
		return StatusOther
	}
	return int(status / 100)
}

// Summary is what one agent's records add up to over one bucket of time.
// Every field merges exactly.
type Summary struct {
	Requests int64
	Status   [statusGroups]int64

	RequestBytes  int64 // bytes received from clients, records that carry it
	ResponseBytes int64 // bytes sent to clients, records that carry it
	// ResponseBytesRecords counts the records that carried a response
	// size; when it is 0 the bytes sent are unknown, not 0.
	ResponseBytesRecords int64

	Latency       Histogram // total time, records that carry it
	OriginLatency Histogram // time in the backend; empty when no record has it

	Historical  int64 // records the agent read from before the stream
	NoTimestamp int64 // records filed under the time they were ingested
	// Unreadable counts records that could not be read; they are not
	// requests.
	Unreadable int64
	// Formats counts records by the log format they were read from; a
	// falling share of one format is what parser alerts watch.
	Formats map[string]int64

	StatusCodes TopK
	Routers     TopK
	Services    TopK
	Hosts       TopK
	EntryPoints TopK
	Paths       TopK
	UserAgents  TopK
	Countries   TopK
}

// NewSummary returns an empty summary.
func NewSummary() *Summary { return &Summary{} }

// Add counts one record.
func (s *Summary) Add(r Record) {
	s.Requests++
	s.Status[StatusGroup(r.Status, r.HasStatus)]++
	if r.HasRequestBytes && r.RequestBytes > 0 {
		s.RequestBytes += r.RequestBytes
	}
	if r.HasResponseBytes && r.ResponseBytes >= 0 {
		s.ResponseBytes += r.ResponseBytes
		s.ResponseBytesRecords++
	}
	if r.HasDuration {
		s.Latency.Add(r.DurationMs)
	}
	if r.HasOriginDuration {
		s.OriginLatency.Add(r.OriginDurationMs)
	}
	if r.Historical {
		s.Historical++
	}
	if !r.HasTime {
		s.NoTimestamp++
	}
	if s.Formats == nil {
		s.Formats = map[string]int64{}
	}
	s.Formats[formatKey(r.Format)]++

	code := NotAvailable
	if r.HasStatus {
		code = strconv.FormatInt(r.Status, 10)
	}
	s.StatusCodes.Add(code, 1)
	s.Routers.Add(keyOf(r.Router), 1)
	s.Services.Add(keyOf(r.Service), 1)
	s.Hosts.Add(keyOf(r.Host), 1)
	s.EntryPoints.Add(keyOf(r.EntryPoint), 1)
	s.Paths.Add(keyOf(r.Path), 1)
	ua := r.UserAgent
	if ua == "" {
		ua = NotAvailable
	}
	s.UserAgents.Add(keyOf(ua), 1)
	// Countries hold a code, Private or Unknown, never an address.
	// Summaries written before countries were looked up hold Unknown only;
	// they are never rewritten.
	country := r.Country
	if country == "" {
		country = Unknown
	}
	s.Countries.Add(keyOf(country), 1)
}

// formatKey bounds the format names to the ones the agent sends.
func formatKey(f string) string {
	switch f {
	case "json", "common", "generic_clf":
		return f
	case "":
		return NotAvailable
	}
	return "other"
}

// Merge adds o into s.
func (s *Summary) Merge(o *Summary) {
	s.Requests += o.Requests
	for i := range s.Status {
		s.Status[i] += o.Status[i]
	}
	s.RequestBytes += o.RequestBytes
	s.ResponseBytes += o.ResponseBytes
	s.ResponseBytesRecords += o.ResponseBytesRecords
	s.Latency.Merge(&o.Latency)
	s.OriginLatency.Merge(&o.OriginLatency)
	s.Historical += o.Historical
	s.NoTimestamp += o.NoTimestamp
	s.Unreadable += o.Unreadable
	if len(o.Formats) > 0 && s.Formats == nil {
		s.Formats = map[string]int64{}
	}
	for k, n := range o.Formats {
		s.Formats[k] += n
	}
	for i, d := range s.dims() {
		d.Merge(o.dims()[i])
	}
}

// dims lists the top lists in a fixed order.
func (s *Summary) dims() []*TopK {
	return []*TopK{&s.StatusCodes, &s.Routers, &s.Services, &s.Hosts, &s.EntryPoints, &s.Paths, &s.UserAgents, &s.Countries}
}

var dimNames = []string{"statusCodes", "routers", "services", "hosts", "entryPoints", "paths", "userAgents", "countries"}

// Clone returns a deep copy.
func (s *Summary) Clone() *Summary {
	c := *s
	c.Latency = s.Latency.clone()
	c.OriginLatency = s.OriginLatency.clone()
	c.Formats = maps.Clone(s.Formats)
	for i, d := range c.dims() {
		*d = s.dims()[i].clone()
	}
	return &c
}

// Errors4xx and Errors5xx are the client and server error answers.
func (s *Summary) Errors4xx() int64 { return s.Status[Status4xx] }

// Errors5xx counts answers from 500 to 599.
func (s *Summary) Errors5xx() int64 { return s.Status[Status5xx] }

// Approximate reports whether any top list overflowed.
func (s *Summary) Approximate() bool {
	for _, d := range s.dims() {
		if d.Approximate() {
			return true
		}
	}
	return false
}

// Check reports a summary whose parts disagree, such as a top list that
// does not add up to the request total.
func (s *Summary) Check() error {
	var sum int64
	for _, n := range s.Status {
		sum += n
	}
	if sum != s.Requests {
		return fmt.Errorf("status groups add up to %d, requests are %d", sum, s.Requests)
	}
	for i, d := range s.dims() {
		if t := d.Total(); t != s.Requests {
			return fmt.Errorf("%s add up to %d, requests are %d", dimNames[i], t, s.Requests)
		}
	}
	if s.Latency.Count > s.Requests || s.OriginLatency.Count > s.Requests {
		return errors.New("more latencies than requests")
	}
	return nil
}

// summaryVersion is the stored form's version; a newer one is refused.
const summaryVersion = 1

type summaryJSON struct {
	Version              int              `json:"v"`
	Requests             int64            `json:"r"`
	Status               []int64          `json:"st"`
	RequestBytes         int64            `json:"bi,omitempty"`
	ResponseBytes        int64            `json:"bo,omitempty"`
	ResponseBytesRecords int64            `json:"bon,omitempty"`
	Latency              Histogram        `json:"lat"`
	OriginLatency        Histogram        `json:"olat"`
	Historical           int64            `json:"hist,omitempty"`
	NoTimestamp          int64            `json:"nots,omitempty"`
	Unreadable           int64            `json:"bad,omitempty"`
	Formats              map[string]int64 `json:"fmt,omitempty"`
	Dims                 map[string]TopK  `json:"d"`
}

// Encode returns the stored form of s.
func (s *Summary) Encode() ([]byte, error) {
	out := summaryJSON{
		Version: summaryVersion, Requests: s.Requests, Status: s.Status[:],
		RequestBytes: s.RequestBytes, ResponseBytes: s.ResponseBytes, ResponseBytesRecords: s.ResponseBytesRecords,
		Latency: s.Latency, OriginLatency: s.OriginLatency, Historical: s.Historical, NoTimestamp: s.NoTimestamp, Unreadable: s.Unreadable,
		Formats: s.Formats, Dims: map[string]TopK{},
	}
	for i, d := range s.dims() {
		if len(d.Items) > 0 || d.Other > 0 {
			out.Dims[dimNames[i]] = *d
		}
	}
	return json.Marshal(out)
}

// Decode reads a stored summary and checks that it adds up.
func Decode(b []byte) (*Summary, error) {
	var in summaryJSON
	if err := json.Unmarshal(b, &in); err != nil {
		return nil, fmt.Errorf("summary: %w", err)
	}
	if in.Version != summaryVersion {
		return nil, fmt.Errorf("summary: version %d is not known", in.Version)
	}
	if len(in.Status) != statusGroups {
		return nil, errors.New("summary: status groups are missing")
	}
	s := &Summary{Requests: in.Requests, RequestBytes: in.RequestBytes, ResponseBytes: in.ResponseBytes,
		ResponseBytesRecords: in.ResponseBytesRecords, Latency: in.Latency, OriginLatency: in.OriginLatency,
		Historical: in.Historical, NoTimestamp: in.NoTimestamp, Unreadable: in.Unreadable, Formats: in.Formats}
	copy(s.Status[:], in.Status)
	for i, d := range s.dims() {
		*d = in.Dims[dimNames[i]]
	}
	if err := s.Check(); err != nil {
		return nil, fmt.Errorf("summary: %w", err)
	}
	return s, nil
}
