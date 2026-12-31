package geo

import (
	"context"
	"fmt"
	"net/netip"
	"net/url"
)

// ip2Location reads api.ip2location.io answers from
// GET <base>/?ip=<address>&format=json[&key=<key>] (#237). Without a key
// it uses the service's keyless mode. The key travels only in the query;
// errors and logs never show it (see httpProvider.get). "-" fields and a
// 0,0 position are unknown.
type ip2Location struct {
	httpProvider
	key string
}

type ip2LocationAnswer struct {
	CountryCode string   `json:"country_code"`
	CityName    string   `json:"city_name"`
	Latitude    *float64 `json:"latitude"`
	Longitude   *float64 `json:"longitude"`
	Error       *struct {
		Code int `json:"error_code"`
	} `json:"error"`
}

func (p ip2Location) Lookup(ctx context.Context, ip netip.Addr) (Location, bool, error) {
	u := *p.base
	u.Path += "/"
	q := url.Values{"ip": {ip.String()}, "format": {"json"}}
	if p.key != "" {
		q.Set("key", p.key)
	}
	u.RawQuery = q.Encode()
	var a ip2LocationAnswer
	if err := p.get(ctx, &u, &a); err != nil {
		return Location{}, false, err
	}
	if a.Error != nil {
		return Location{}, false, fmt.Errorf("%s: the service refused the lookup (code %d)", p.name, a.Error.Code)
	}
	loc, found := location(a.CountryCode, a.CityName, a.Latitude, a.Longitude)
	return loc, found, nil
}
