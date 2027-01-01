package geo

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net/netip"
	"os"
	"strings"
	"time"

	"github.com/oschwald/maxminddb-golang/v2"
)

// schema is the record layout of a database.
type schema int

const (
	// schemaGeoIP2 is the MaxMind GeoIP2/GeoLite2 layout, also used by
	// DB-IP's MMDB files: nested country, city and location maps.
	schemaGeoIP2 schema = iota
	// schemaIPinfo is the IPinfo Lite layout: flat country fields, no city
	// and no coordinates (#27).
	schemaIPinfo
)

// schemaOf picks the layout from the file's database_type.
func schemaOf(databaseType string) schema {
	if strings.Contains(strings.ToLower(databaseType), "ipinfo") {
		return schemaIPinfo
	}
	return schemaGeoIP2
}

// database is one loaded copy of the file. It is read into memory, not
// mapped, so a file overwritten in place can't fault a lookup in flight.
type database struct {
	reader *maxminddb.Reader
	schema schema
	typ    string
	built  time.Time
	file   os.FileInfo
}

// loadError is a load failure whose text never holds the path. The
// wrapped error, which may, is for the server log only.
type loadError struct {
	msg string
	err error
}

func (e *loadError) Error() string { return e.msg }
func (e *loadError) Unwrap() error { return e.err }

// openDatabase reads the file at path for reading only and parses it.
func openDatabase(path string, maxBytes int64) (*database, error) {
	f, err := os.Open(path)
	if err != nil {
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return nil, &loadError{"the GeoIP database file does not exist", err}
		case errors.Is(err, fs.ErrPermission):
			return nil, &loadError{"the dashboard may not read the GeoIP database file", err}
		}
		return nil, &loadError{"the GeoIP database file cannot be opened", err}
	}
	defer func() { _ = f.Close() }() // opened for reading only
	fi, err := f.Stat()
	if err != nil {
		return nil, &loadError{"the GeoIP database file cannot be read", err}
	}
	if !fi.Mode().IsRegular() {
		return nil, &loadError{"the GeoIP database path is not a regular file", nil}
	}
	if fi.Size() > maxBytes {
		return nil, &loadError{fmt.Sprintf("the GeoIP database file is larger than %d MiB", maxBytes>>20), nil}
	}
	buf, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, &loadError{"the GeoIP database file cannot be read", err}
	}
	if int64(len(buf)) > maxBytes {
		return nil, &loadError{fmt.Sprintf("the GeoIP database file is larger than %d MiB", maxBytes>>20), nil}
	}
	reader, err := maxminddb.OpenBytes(buf)
	if err != nil {
		return nil, &loadError{"the GeoIP database file is not a valid MMDB database", err}
	}
	db := &database{
		reader: reader,
		schema: schemaOf(reader.Metadata.DatabaseType),
		typ:    reader.Metadata.DatabaseType,
		file:   fi,
	}
	if e := uint64(reader.Metadata.BuildEpoch); e > 0 && e <= math.MaxInt64 {
		db.built = time.Unix(int64(e), 0).UTC()
	}
	return db, nil
}

// sameFile reports whether fi is the file this copy was read from,
// unchanged: same file, size and modification time.
func (db *database) sameFile(fi os.FileInfo) bool {
	return os.SameFile(db.file, fi) && fi.Size() == db.file.Size() && fi.ModTime().Equal(db.file.ModTime())
}

// geoIP2Record holds the GeoIP2 fields the dashboard uses.
type geoIP2Record struct {
	Country struct {
		ISOCode string `maxminddb:"iso_code"`
	} `maxminddb:"country"`
	City struct {
		Names struct {
			EN string `maxminddb:"en"`
		} `maxminddb:"names"`
	} `maxminddb:"city"`
	// Subdivisions are largest first; the first is the region.
	Subdivisions []struct {
		ISOCode string `maxminddb:"iso_code"`
		Names   struct {
			EN string `maxminddb:"en"`
		} `maxminddb:"names"`
	} `maxminddb:"subdivisions"`
	Location struct {
		Latitude  *float64 `maxminddb:"latitude"`
		Longitude *float64 `maxminddb:"longitude"`
	} `maxminddb:"location"`
}

// ipinfoRecord holds the IPinfo Lite fields the dashboard uses.
type ipinfoRecord struct {
	CountryCode string `maxminddb:"country_code"`
}

// lookup finds ip in the file. found is false when the file has no record
// with a valid country for it.
func (db *database) lookup(ip netip.Addr) (Location, bool, error) {
	if ip.Is6() && db.reader.Metadata.IPVersion == 4 {
		return Location{}, false, nil
	}
	res := db.reader.Lookup(ip)
	if err := res.Err(); err != nil {
		return Location{}, false, fmt.Errorf("geoip lookup: %w", err)
	}
	if !res.Found() {
		return Location{}, false, nil
	}
	var loc Location
	switch db.schema {
	case schemaIPinfo:
		var rec ipinfoRecord
		if err := res.Decode(&rec); err != nil {
			return Location{}, false, fmt.Errorf("geoip record: %w", err)
		}
		loc.CountryCode = countryCode(rec.CountryCode)
	default:
		var rec geoIP2Record
		if err := res.Decode(&rec); err != nil {
			return Location{}, false, fmt.Errorf("geoip record: %w", err)
		}
		loc.CountryCode = countryCode(rec.Country.ISOCode)
		loc.City = strings.TrimSpace(rec.City.Names.EN)
		if len(rec.Subdivisions) > 0 {
			loc.RegionCode = regionCode(rec.Subdivisions[0].ISOCode)
			loc.Region = strings.TrimSpace(rec.Subdivisions[0].Names.EN)
		}
		loc.Latitude, loc.Longitude = coordinates(rec.Location.Latitude, rec.Location.Longitude)
	}
	if loc.CountryCode == "" {
		return Location{}, false, nil
	}
	return loc, true, nil
}

// countryCode upper-cases a two-letter code and drops anything else.
func countryCode(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	if len(s) != 2 || s[0] < 'A' || s[0] > 'Z' || s[1] < 'A' || s[1] > 'Z' {
		return ""
	}
	return s
}

// regionCode upper-cases an ISO 3166-2 subdivision code (the part after
// the country, such as BY) and drops anything else: 1 to 3 letters or
// digits.
func regionCode(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	if len(s) < 1 || len(s) > 3 {
		return ""
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < 'A' || c > 'Z') && (c < '0' || c > '9') {
			return ""
		}
	}
	return s
}

// hasCities reports whether a file of this type can name cities and
// regions: a GeoIP2-layout file whose type says City (GeoLite2-City,
// GeoIP2-City, DB-IP City). Country files and IPinfo Lite cannot.
func hasCities(s schema, databaseType string) bool {
	return s == schemaGeoIP2 && strings.Contains(strings.ToLower(databaseType), "city")
}

// coordinates keeps a pair only when both are present, finite, in range
// and not the 0,0 placeholder some files use for "unknown".
func coordinates(lat, lon *float64) (*float64, *float64) {
	if lat == nil || lon == nil {
		return nil, nil
	}
	a, o := *lat, *lon
	if math.IsNaN(a) || math.IsNaN(o) || a < -90 || a > 90 || o < -180 || o > 180 || (a == 0 && o == 0) {
		return nil, nil
	}
	return &a, &o
}
