package httpapi

import (
	"testing"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/geo"
)

// TestGeographyCollectionStates: the breakdown and city states say why a
// level is empty.
func TestGeographyCollectionStates(t *testing.T) {
	for _, c := range []struct {
		st         geo.Status
		bd, cities string
	}{
		{geo.Status{}, "off", "off"},
		{geo.Status{BreakdownOn: true}, "no_database", "off"},
		{geo.Status{BreakdownOn: true, CitiesOn: true}, "no_database", "no_database"},
		{geo.Status{BreakdownOn: true, CitiesOn: true, Loaded: true}, "on", "no_city_data"},
		{geo.Status{BreakdownOn: true, CitiesOn: true, Loaded: true, Cities: true}, "on", "on"},
		{geo.Status{BreakdownOn: true, Loaded: true, Cities: true}, "on", "off"},
	} {
		if bd, ci := string(breakdownState(c.st)), string(citiesState(c.st)); bd != c.bd || ci != c.cities {
			t.Errorf("%+v: %s %s, want %s %s", c.st, bd, ci, c.bd, c.cities)
		}
	}
}
