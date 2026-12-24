package geo

import (
	"context"
	"net/netip"
)

// ipWhoIs reads ipwho.is answers, and the ip-api.com field names v3 also
// accepted, from GET <base>/<address>. It ports v3's parseProviderPayload,
// except that only an ISO country code locates an address: a country name
// alone is unknown.
type ipWhoIs struct{ httpProvider }

type ipWhoIsAnswer struct {
	Success     *bool    `json:"success"`
	Status      string   `json:"status"`
	CountryCode string   `json:"country_code"`
	CountryAlt  string   `json:"countryCode"`
	City        string   `json:"city"`
	Latitude    *float64 `json:"latitude"`
	Lat         *float64 `json:"lat"`
	Longitude   *float64 `json:"longitude"`
	Lon         *float64 `json:"lon"`
}

func (p ipWhoIs) Lookup(ctx context.Context, ip netip.Addr) (Location, bool, error) {
	var a ipWhoIsAnswer
	if err := p.get(ctx, p.base.JoinPath(ip.String()), &a); err != nil {
		return Location{}, false, err
	}
	if (a.Success != nil && !*a.Success) || a.Status == "fail" {
		return Location{}, false, nil
	}
	loc, found := location(cmpOr(a.CountryCode, a.CountryAlt), a.City, firstOf(a.Latitude, a.Lat), firstOf(a.Longitude, a.Lon))
	return loc, found, nil
}

func firstOf(a, b *float64) *float64 {
	if a != nil {
		return a
	}
	return b
}
