package httpapi

import (
	"context"
	"log/slog"
	"math"
	"net/http"
	"net/netip"
	"strconv"
	"unicode/utf8"

	"github.com/oapi-codegen/nullable"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/apitime"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/geo"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
)

// Geography routes as the generated server registers them.
const (
	geographyStatusRoute = http.MethodGet + " " + BaseURL + "/geography/status"
	geographyLookupRoute = http.MethodPost + " " + BaseURL + "/geography/lookup"
)

// maxLookupAddresses is the contract's GeoLookupRequest.addresses maxItems.
const maxLookupAddresses = 100

// maxDatabaseName is the contract's GeographyStatus.database maxLength.
const maxDatabaseName = 128

// GeographySource locates client addresses (package geo). LookupAll
// bounds the remote work of one request.
type GeographySource interface {
	LookupAll(ctx context.Context, ips []netip.Addr) []geo.Answer
	Status() geo.Status
}

// geographyHandlers serves the GeoIP status and address lookups.
// authorize has already checked geography:read. The status never names
// the database's path, for any role: the path is in the server log only.
// The embedded interface is nil: only the two methods below are routed to
// it.
type geographyHandlers struct {
	gen.ServerInterface
	src GeographySource
	log *slog.Logger
}

func (h geographyHandlers) routes() map[string]http.HandlerFunc {
	wrapper := &gen.ServerInterfaceWrapper{Handler: h, ErrorHandlerFunc: writeRequestError}
	return map[string]http.HandlerFunc{
		geographyStatusRoute: wrapper.GetGeographyStatus,
		geographyLookupRoute: wrapper.LookupGeography,
	}
}

func (h geographyHandlers) GetGeographyStatus(w http.ResponseWriter, _ *http.Request, _ gen.GetGeographyStatusParams) {
	st := h.src.Status()
	body := gen.GeographyStatus{
		Available:          st.Loaded,
		Database:           nullable.NewNullNullable[string](),
		BuiltAt:            nullable.NewNullNullable[gen.Timestamp](),
		MaxLookupAddresses: gen.N100,
		Breakdown:          breakdownState(st),
		Cities:             citiesState(st),
	}
	body.Cache.Entries = int64(st.Cache.Entries)
	body.Cache.MaxEntries = int64(st.Cache.MaxEntries)
	body.Cache.Hits = clampInt64(st.Cache.Hits)
	body.Cache.Misses = clampInt64(st.Cache.Misses)
	if st.Loaded && st.DatabaseType != "" {
		body.Database = nullable.NewNullableWithValue(cutTo(st.DatabaseType, maxDatabaseName))
	}
	if st.Loaded && !st.BuiltAt.IsZero() {
		body.BuiltAt = nullable.NewNullableWithValue(apitime.New(st.BuiltAt))
	}
	writeJSON(w, http.StatusOK, body)
}

func (h geographyHandlers) LookupGeography(w http.ResponseWriter, r *http.Request, _ gen.LookupGeographyParams) {
	var req gen.GeoLookupRequest
	if !decode(w, r, &req) {
		return
	}
	if n := len(req.Addresses); n == 0 || n > maxLookupAddresses {
		invalidField(w, r, http.StatusUnprocessableEntity, "addresses", "Send 1 to 100 addresses.")
		return
	}
	ips := make([]netip.Addr, len(req.Addresses))
	for i, a := range req.Addresses {
		ip, ok := parseAddress(a)
		if !ok {
			invalidField(w, r, http.StatusUnprocessableEntity, "addresses["+strconv.Itoa(i)+"]",
				"Each address must be an IPv4 or IPv6 address, such as 192.0.2.1 or 2001:db8::1.")
			return
		}
		ips[i] = ip
	}
	var res gen.GeoLookupResult
	res.Items = make([]struct {
		Address     gen.IpAddress                      `json:"address"`
		City        nullable.Nullable[string]          `json:"city"`
		CountryCode nullable.Nullable[gen.CountryCode] `json:"countryCode"`
		Kind        gen.GeoLookupResultItemsKind       `json:"kind"`
		Latitude    nullable.Nullable[float32]         `json:"latitude"`
		Longitude   nullable.Nullable[float32]         `json:"longitude"`
	}, len(ips))
	answers := h.src.LookupAll(r.Context(), ips)
	for i, ip := range ips {
		item := &res.Items[i]
		// The address comes back in its canonical form (RFC 5952,
		// IPv4-mapped addresses as IPv4), the same form the web app uses.
		item.Address = ip.String()
		item.Kind = gen.GeoLookupResultItemsKindUnknown
		item.City = nullable.NewNullNullable[string]()
		item.CountryCode = nullable.NewNullNullable[gen.CountryCode]()
		item.Latitude = nullable.NewNullNullable[float32]()
		item.Longitude = nullable.NewNullNullable[float32]()
		if geo.Private(ip) {
			item.Kind = gen.GeoLookupResultItemsKindPrivate
			continue
		}
		loc, src, err := answers[i].Location, answers[i].Source, answers[i].Err
		if err != nil {
			h.log.DebugContext(r.Context(), "GeoIP lookup failed", "request_id", RequestIDFrom(r.Context()), "error", err)
		}
		if src == geo.SourcePrivate { // a configured internal range (#207)
			item.Kind = gen.GeoLookupResultItemsKindPrivate
			continue
		}
		if src == geo.SourceNone || loc.CountryCode == "" {
			continue
		}
		item.Kind = gen.GeoLookupResultItemsKindPublic
		item.CountryCode = nullable.NewNullableWithValue(loc.CountryCode)
		if loc.City != "" {
			item.City = nullable.NewNullableWithValue(cutTo(loc.City, 256))
		}
		if loc.Latitude != nil && loc.Longitude != nil {
			item.Latitude = nullable.NewNullableWithValue(float32(*loc.Latitude))
			item.Longitude = nullable.NewNullableWithValue(float32(*loc.Longitude))
		}
	}
	writeJSON(w, http.StatusOK, res)
}

// breakdownState says whether places are counted by service and router.
func breakdownState(st geo.Status) gen.GeographyStatusBreakdown {
	switch {
	case !st.BreakdownOn:
		return gen.GeographyStatusBreakdownOff
	case !st.Loaded:
		return gen.GeographyStatusBreakdownNoDatabase
	}
	return gen.GeographyStatusBreakdownOn
}

// citiesState says whether regions and cities are counted.
func citiesState(st geo.Status) gen.GeographyStatusCities {
	switch {
	case !st.CitiesOn:
		return gen.GeographyStatusCitiesOff
	case !st.Loaded:
		return gen.GeographyStatusCitiesNoDatabase
	case !st.Cities:
		return gen.GeographyStatusCitiesNoCityData
	}
	return gen.GeographyStatusCitiesOn
}

// parseAddress accepts what the contract's IpAddress allows: 2 to 45
// characters of hex digits, dots and colons that make an IPv4 or IPv6
// address. Zones and ports are refused.
func parseAddress(s string) (netip.Addr, bool) {
	if len(s) < 2 || len(s) > 45 {
		return netip.Addr{}, false
	}
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c >= '0' && c <= '9', c >= 'a' && c <= 'f', c >= 'A' && c <= 'F', c == ':', c == '.':
		default:
			return netip.Addr{}, false
		}
	}
	// The contract takes the bare address only, so no port or zone: the
	// result is what geo.Normalize gives for the same text.
	ip, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Addr{}, false
	}
	return ip.Unmap(), true
}

// clampInt64 keeps a counter inside the contract's int64.
func clampInt64(n uint64) int64 {
	return int64(min(n, math.MaxInt64))
}

// cutTo shortens s to at most n characters.
func cutTo(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}
