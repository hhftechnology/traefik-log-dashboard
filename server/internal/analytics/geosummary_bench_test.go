package analytics

import (
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/geo"
)

// The storage and query cost of the geography breakdown (T27.9). Run with
//
//	go test ./internal/analytics -run '^$' -bench Geo -benchmem
//
// Each case builds one hour of traffic from a number of countries, cities,
// services and routers, with a skewed mix like real traffic: a few places
// and services take most requests. It reports the stored size of that hour
// (gzip JSON, as the sink writes it), with and without cities, the cost of
// counting one request, and the cost of reading a month of hour rows.

type geoScale struct {
	name                                    string
	countries, citiesPer, services, routers int
	requestsPerHour                         int
}

var geoScales = []geoScale{
	{"small", 20, 5, 20, 20, 20_000},
	{"medium", 80, 15, 100, 120, 200_000},
	{"large", 180, 40, 400, 500, 1_000_000},
}

// skew picks 0..n-1 with the lower numbers far more likely.
func skew(r *rand.Rand, n int) int {
	x := r.Float64()
	return int(float64(n) * x * x * x)
}

func geoTraffic(s geoScale, seed uint64) []Record {
	r := rand.New(rand.NewPCG(seed, 27))
	out := make([]Record, s.requestsPerHour)
	for i := range out {
		c := skew(r, s.countries)
		country := fmt.Sprintf("%c%c", 'A'+c/26, 'A'+c%26)
		city := skew(r, s.citiesPer)
		region := fmt.Sprintf("R%d", city/3)
		p := geo.Place{Country: country, RegionCode: region, Region: "Region " + region, City: fmt.Sprintf("City %d of %s", city, country), Latitude: pt(48.1), Longitude: pt(11.5)}
		if r.IntN(20) == 0 { // some addresses have no city
			p = geo.Place{Country: country}
		}
		svc := skew(r, s.services)
		out[i] = Record{
			Country: country,
			Place:   p,
			Service: fmt.Sprintf("service-%d@docker", svc),
			Router:  fmt.Sprintf("router-%d@docker", (svc*7+skew(r, 3))%s.routers),
		}
	}
	return out
}

func geoHour(recs []Record, cities bool) *GeoSummary {
	g := NewGeoSummary()
	for _, rec := range recs {
		g.AddGeo(rec, cities)
	}
	g.Trim() // the caps the sink's merge applies to every stored row
	return g
}

// BenchmarkGeoHourSize reports one hour row's stored bytes.
func BenchmarkGeoHourSize(b *testing.B) {
	for _, s := range geoScales {
		recs := geoTraffic(s, 1)
		for _, cities := range []bool{false, true} {
			b.Run(fmt.Sprintf("%s/cities=%v", s.name, cities), func(b *testing.B) {
				g := geoHour(recs, cities)
				var size int
				for b.Loop() {
					raw, err := g.Encode()
					if err != nil {
						b.Fatal(err)
					}
					size = len(raw)
				}
				b.ReportMetric(float64(size), "bytes/hour-row")
				b.ReportMetric(float64(size)*24*90/1e6, "MB/90-days-of-hours")
			})
		}
	}
}

// BenchmarkGeoAddGeo reports the cost of counting one request.
func BenchmarkGeoAddGeo(b *testing.B) {
	for _, s := range geoScales[1:2] {
		recs := geoTraffic(s, 2)
		for _, cities := range []bool{false, true} {
			b.Run(fmt.Sprintf("%s/cities=%v", s.name, cities), func(b *testing.B) {
				g := NewGeoSummary()
				i := 0
				for b.Loop() {
					g.AddGeo(recs[i%len(recs)], cities)
					i++
				}
			})
		}
	}
}

// BenchmarkGeoMonthRead reports reading 30 days of geography rows, as a
// 30-day drill-down read does: 30 day rows and 48 edge hour rows, and, for
// comparison, the 720 hour rows a read of hours only would take.
func BenchmarkGeoMonthRead(b *testing.B) {
	for _, s := range geoScales[:2] {
		small := s
		small.requestsPerHour /= 20
		hours := make([][]byte, 0, 24)
		day := NewGeoSummary()
		for h := range 24 {
			g := geoHour(geoTraffic(small, uint64(h+10)), true)
			raw, err := g.Encode()
			if err != nil {
				b.Fatal(err)
			}
			hours = append(hours, raw)
			day.Merge(g)
		}
		dayRaw, err := day.Encode()
		if err != nil {
			b.Fatal(err)
		}
		read := func(b *testing.B, days, edge int) {
			for b.Loop() {
				total := NewGeoSummary()
				for i := range days + edge {
					raw := dayRaw
					if i >= days {
						raw = hours[i%len(hours)]
					}
					g, err := DecodeGeo(raw)
					if err != nil {
						b.Fatal(err)
					}
					total.Add(g)
				}
				total.Trim()
			}
		}
		b.Run(s.name+"/days-and-edges", func(b *testing.B) {
			read(b, 30, 48)
			b.ReportMetric(float64(len(dayRaw)), "bytes/day-row")
		})
		b.Run(s.name+"/hours-only", func(b *testing.B) { read(b, 0, 720) })
	}
}
