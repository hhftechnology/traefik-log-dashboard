package geo

import (
	"math"
	"strings"
	"unicode/utf8"
)

// Place is where one record's client address is, as the summaries keep
// it: never the address itself. Country is an upper-case ISO code,
// CountryPrivate or CountryUnknown. Region and City are empty when the
// file does not know them or is not a City database; Latitude and
// Longitude are the city's point rounded to 0.01 degree, nil when unknown.
type Place struct {
	Country    string
	RegionCode string
	Region     string
	City       string
	Latitude   *float64
	Longitude  *float64
}

// Known reports whether the place has a country code, so a region and a
// city can be keyed under it.
func (p Place) Known() bool { return IsCountryCode(p.Country) }

// Separators and placeholders of place keys. A key reads country, region
// and city joined by PlaceSep; NoValue stands for a part the file does not
// know, so "DE|-|-" is Germany with no region or city.
const (
	PlaceSep = "|"
	NoValue  = "-"
	// MaxPlaceKey is the longest key kept, the summaries' key limit.
	MaxPlaceKey = 256
)

// RegionKey is the place's region key, "DE|BY", or "DE|-" when the region
// is not known; "" when the country is not known.
func (p Place) RegionKey() string {
	if !p.Known() {
		return ""
	}
	return p.Country + PlaceSep + part(p.RegionCode)
}

// CityKey is the place's city key, "DE|BY|Munich", with NoValue for an
// unknown region or city; "" when the country is not known. A city name
// never holds the separator and the key is cut to MaxPlaceKey bytes.
func (p Place) CityKey() string {
	if !p.Known() {
		return ""
	}
	return cutKey(p.RegionKey() + PlaceSep + part(p.City))
}

// part is a key part: NoValue for "", the separator replaced with "/".
func part(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || s == NoValue {
		return NoValue
	}
	return strings.ReplaceAll(s, PlaceSep, "/")
}

// cutKey cuts a key to MaxPlaceKey bytes on a rune boundary.
func cutKey(s string) string {
	if len(s) <= MaxPlaceKey {
		return s
	}
	s = s[:MaxPlaceKey]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// SplitPlaceKey reads a region or city key back into its parts; a NoValue
// part comes back as "". ok is false for a key that is not one.
func SplitPlaceKey(key string) (country, region, city string, ok bool) {
	parts := strings.SplitN(key, PlaceSep, 3)
	if len(parts) < 2 || !IsCountryCode(parts[0]) {
		return "", "", "", false
	}
	unset := func(s string) string {
		if s == NoValue {
			return ""
		}
		return s
	}
	country, region = parts[0], unset(parts[1])
	if len(parts) == 3 {
		city = unset(parts[2])
	}
	return country, region, city, true
}

// round2 rounds a coordinate to 0.01 degree, about 1 km.
func round2(p *float64) *float64 {
	if p == nil {
		return nil
	}
	v := math.Round(*p*100) / 100
	return &v
}

// PlaceOf is the place of a record's client address, read from the local
// file only, like CountryKey: private and internal addresses are
// CountryPrivate, unreadable or unlisted ones CountryUnknown, and no
// remote provider is ever asked. One file lookup gives the country, the
// region and the city together.
func (r *Resolver) PlaceOf(host, addr string) Place {
	ip, ok := ClientAddress(host, addr)
	if !ok {
		return Place{Country: CountryUnknown}
	}
	switch r.Classify(ip) {
	case ClassPublic:
	case ClassInvalid:
		return Place{Country: CountryUnknown}
	default:
		return Place{Country: CountryPrivate}
	}
	db := r.db.Load()
	if db == nil {
		return Place{Country: CountryUnknown}
	}
	loc, found, _ := db.lookup(ip)
	if !found || !IsCountryCode(loc.CountryCode) {
		return Place{Country: CountryUnknown}
	}
	return Place{
		Country:    loc.CountryCode,
		RegionCode: loc.RegionCode,
		Region:     loc.Region,
		City:       loc.City,
		Latitude:   round2(loc.Latitude),
		Longitude:  round2(loc.Longitude),
	}
}

// CitiesAvailable reports whether the loaded file can name regions and
// cities.
func (r *Resolver) CitiesAvailable() bool {
	db := r.db.Load()
	return db != nil && hasCities(db.schema, db.typ)
}
