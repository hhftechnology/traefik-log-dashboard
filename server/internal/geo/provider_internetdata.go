package geo

import (
	"context"
	"net/netip"
)

// internetData reads api.internetdata.io answers from GET
// <base>/<address>, adapted from PR #236 by UmanShahzad (e06e5b9f). The
// location is nested; most answers are country level, and a city or
// coordinates are used only when the answer has them. A bogon, or an
// empty country, is unknown.
type internetData struct{ httpProvider }

type internetDataAnswer struct {
	IsBogon  bool `json:"is_bogon"`
	Location struct {
		Country   string   `json:"country"`
		City      string   `json:"city"`
		Latitude  *float64 `json:"latitude"`
		Longitude *float64 `json:"longitude"`
	} `json:"location"`
}

func (p internetData) Lookup(ctx context.Context, ip netip.Addr) (Location, bool, error) {
	var a internetDataAnswer
	if err := p.get(ctx, p.base.JoinPath(ip.String()), &a); err != nil {
		return Location{}, false, err
	}
	if a.IsBogon {
		return Location{}, false, nil
	}
	l := a.Location
	loc, found := location(l.Country, l.City, l.Latitude, l.Longitude)
	return loc, found, nil
}
