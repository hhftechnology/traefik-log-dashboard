package analytics

import (
	"encoding/json"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/geo"
	"strings"
	"time"
	"unicode/utf8"
)

// Record holds the fields of one access record a summary uses. Client
// addresses, full URLs, query strings and header values are not part of
// it: default summaries never store them.
type Record struct {
	Time    time.Time
	HasTime bool

	Status    int64 // downstream status
	HasStatus bool

	DurationMs        int64
	HasDuration       bool
	OriginDurationMs  int64
	HasOriginDuration bool

	RequestBytes     int64
	HasRequestBytes  bool
	ResponseBytes    int64
	HasResponseBytes bool

	Format     string
	Router     string // "" when the record has none
	Service    string
	Host       string
	EntryPoint string
	Path       string // without the query string
	UserAgent  string // the family, never the header value
	// Country is the client's ISO country code, Private or Unknown, as a
	// Locator worked it out when the record was read; "" counts as
	// Unknown. The address it came from is not kept.
	Country string
	// Place is where the client address is, when the Locator can name it
	// (geo.Resolver.PlaceOf); only the geography breakdown reads it.
	Place geo.Place

	// Historical marks a record the agent read from before the stream
	// started; it is counted, not left out. The stream does not carry the
	// mark yet, so ingestion never sets it.
	Historical bool
}

// logRecord is the agent's record (api/events/log.schema.json), the
// fields summaries read. Absent fields are null.
type logRecord struct {
	Format                 string     `json:"format"`
	Timestamp              *time.Time `json:"timestamp"`
	RequestHost            *string    `json:"requestHost"`
	RequestPath            *string    `json:"requestPath"`
	DownstreamStatus       *int64     `json:"downstreamStatus"`
	DurationMs             *int64     `json:"durationMs"`
	OriginDurationMs       *int64     `json:"originDurationMs"`
	RequestContentBytes    *int64     `json:"requestContentBytes"`
	DownstreamContentBytes *int64     `json:"downstreamContentBytes"`
	EntryPointName         *string    `json:"entryPointName"`
	RouterName             *string    `json:"routerName"`
	ServiceName            *string    `json:"serviceName"`
	ClientHost             *string    `json:"clientHost"`
	ClientAddr             *string    `json:"clientAddr"`
	Headers                struct {
		Request map[string]string `json:"request"`
	} `json:"headers"`
}

// Locator gives the summary key of a record's client address, from
// Traefik's client host and client address fields: an ISO country code,
// Private or Unknown (geo.Resolver.CountryKey).
type Locator interface {
	CountryKey(clientHost, clientAddr string) string
}

// PlaceLocator is a Locator that also names the region and city of an
// address, in the same lookup.
type PlaceLocator interface {
	Locator
	PlaceOf(clientHost, clientAddr string) geo.Place
}

// ParseRecord reads the fields a summary needs from one agent record,
// with every country Unknown.
func ParseRecord(raw json.RawMessage) (Record, error) {
	return ParseRecordWith(raw, nil)
}

// ParseRecordWith reads the fields a summary needs from one agent record
// and, when loc is set, the country of its client address. The address is
// passed to loc and dropped.
func ParseRecordWith(raw json.RawMessage, loc Locator) (Record, error) {
	var in logRecord
	if err := json.Unmarshal(raw, &in); err != nil {
		return Record{}, err
	}
	r := Record{Format: in.Format}
	if in.Timestamp != nil && !in.Timestamp.IsZero() {
		r.Time, r.HasTime = in.Timestamp.UTC(), true
	}
	if in.DownstreamStatus != nil {
		r.Status, r.HasStatus = *in.DownstreamStatus, true
	}
	if in.DurationMs != nil {
		r.DurationMs, r.HasDuration = *in.DurationMs, true
	}
	if in.OriginDurationMs != nil {
		r.OriginDurationMs, r.HasOriginDuration = *in.OriginDurationMs, true
	}
	if in.RequestContentBytes != nil {
		r.RequestBytes, r.HasRequestBytes = *in.RequestContentBytes, true
	}
	if in.DownstreamContentBytes != nil {
		r.ResponseBytes, r.HasResponseBytes = *in.DownstreamContentBytes, true
	}
	r.Host = str(in.RequestHost)
	r.Router = str(in.RouterName)
	r.Service = str(in.ServiceName)
	r.EntryPoint = str(in.EntryPointName)
	if in.RequestPath != nil {
		r.Path = PathOnly(*in.RequestPath)
	}
	if ua, ok := userAgentHeader(in.Headers.Request); ok {
		r.UserAgent = UserAgentFamily(ua)
	}
	if pl, ok := loc.(PlaceLocator); ok && pl != nil {
		r.Place = pl.PlaceOf(str(in.ClientHost), str(in.ClientAddr))
		r.Country = r.Place.Country
	} else if loc != nil {
		r.Country = loc.CountryKey(str(in.ClientHost), str(in.ClientAddr))
	}
	return r, nil
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// userAgentHeader finds the User-Agent header whatever its case.
func userAgentHeader(h map[string]string) (string, bool) {
	if v, ok := h["User-Agent"]; ok {
		return v, true
	}
	for k, v := range h {
		if strings.EqualFold(k, "User-Agent") {
			return v, true
		}
	}
	return "", false
}

// PathOnly drops the query string and fragment of a request path.
func PathOnly(p string) string {
	if i := strings.IndexAny(p, "?#"); i >= 0 {
		p = p[:i]
	}
	return p
}

// KeyOf is the top-list key a stored summary keeps for a value, so a
// reader can look a name up the way ingestion stored it.
func KeyOf(v string) string { return keyOf(v) }

// keyOf is the top-list key of a value: NotAvailable when it is missing,
// cut to MaxKeyLength bytes on a rune boundary otherwise.
func keyOf(v string) string {
	if v == "" {
		return NotAvailable
	}
	if len(v) <= MaxKeyLength {
		return v
	}
	cut := MaxKeyLength
	for cut > 0 && !utf8.RuneStart(v[cut]) {
		cut--
	}
	return v[:cut]
}
