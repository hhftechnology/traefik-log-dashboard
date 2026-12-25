package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/analytics"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/analytics/sink"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/geo"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/geo/geotest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/ingest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/postgres"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/postgres/pgtest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/streamcheck"
)

var updateGeoFixtures = flag.Bool("update-geo-fixtures", false,
	"rewrite api/fixtures/getGeographyCountries/aggregate-*.json from the server's answers")

// geoNetworks is the synthetic location file of the geography tests.
var geoNetworks = []geotest.Network{
	{CIDR: "192.0.2.0/24", Country: "DE"},
	{CIDR: "198.51.100.0/25", Country: "US"},
	{CIDR: "198.51.100.128/25", Country: "GB"},
	{CIDR: "2001:db8::/48", Country: "FR"},
	{CIDR: "10.0.0.0/8", Country: "DE"}, // private: never looked up
}

// geoClient is one record's client fields; nil leaves a field out.
type geoClient struct {
	host, addr *string
}

func sp(v string) *string { return &v }

// geoRecords are the records each agent sends: documentation addresses
// the file knows, ones it does not, private, loopback, link-local, CGNAT
// and ULA addresses, a forwarded list, ports, an IPv4-mapped address, and
// fields that hold no address at all.
var geoRecords = map[string][]geoClient{
	"a1": {
		{host: sp("192.0.2.10")},
		{host: sp("192.0.2.11"), addr: sp("192.0.2.11:51234")},
		{addr: sp("192.0.2.12:443")},
		{addr: sp("[2001:db8::5]:443")},
		{host: sp("2001:db8::6")},
		{host: sp("198.51.100.7, 10.0.0.1")},
		{host: sp("198.51.100.200")},
		{host: sp("::ffff:192.0.2.13")},
		{host: sp("203.0.113.9")},      // public, not in the file
		{host: sp("2001:db8:ffff::1")}, // public, not in the file
		{host: sp("10.1.2.3")},
		{host: sp("127.0.0.1")},
		{host: sp("fe80::1")},
		{host: sp("100.64.0.5")},
		{host: sp("fd00::1")},
		{host: sp("not-an-address")},
		{host: sp("192.0.2.300")},
		{},
	},
	"a2": {
		{host: sp("192.0.2.50")},
		{host: sp("192.0.2.51")},
		{host: sp("2001:db8::9")},
		{host: sp("172.16.0.1")},
		{host: sp("198.51.100.129")},
	},
}

// oracleKey works out a record's expected country without the geo
// package: the first address of the client host, or else the client
// address without its port; private ranges by their RFCs, the rest by the
// file's table.
func oracleKey(c geoClient) string {
	var raw string
	switch {
	case c.host != nil:
		raw = strings.TrimSpace(strings.Split(*c.host, ",")[0])
	case c.addr != nil:
		raw = *c.addr
		if ap, err := netip.ParseAddrPort(raw); err == nil {
			raw = ap.Addr().String()
		}
	default:
		return "unknown"
	}
	ip, err := netip.ParseAddr(raw)
	if err != nil {
		return "unknown"
	}
	ip = ip.Unmap()
	for _, p := range []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "127.0.0.0/8", "169.254.0.0/16",
		"100.64.0.0/10", "::1/128", "fe80::/10", "fc00::/7"} {
		if netip.MustParsePrefix(p).Contains(ip) {
			return "private"
		}
	}
	for _, n := range geoNetworks {
		if netip.MustParsePrefix(n.CIDR).Contains(ip) {
			return n.Country
		}
	}
	return "unknown"
}

// oracle counts the expected keys of the named agents.
func oracle(agents ...string) map[string]int64 {
	out := map[string]int64{}
	for _, a := range agents {
		for _, c := range geoRecords[a] {
			out[oracleKey(c)]++
		}
	}
	return out
}

// geoEngine opens the summary store a geography test reads: the site's
// own SQLite store, or a disposable PostgreSQL one.
type geoEngine struct {
	name string
	open func(t *testing.T, site store.Store) store.Store
}

func geoEngines() []geoEngine {
	return []geoEngine{
		{"sqlite", func(_ *testing.T, site store.Store) store.Store { return site }},
		{"postgres", func(t *testing.T, _ store.Store) store.Store {
			pg, err := postgres.Open(context.Background(), postgres.Options{
				URL: pgtest.DSN(t), Schema: pgtest.Schema(t), Dir: t.TempDir(),
				InstallID: "0123456789abcdef0123456789abcdef", MaxConns: 4, StartupTimeout: 30 * time.Second,
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = pg.Close() })
			return pg
		}},
	}
}

// seedGeography registers a1, a2 and a3 on the site's store and on the
// summary store, and ingests geoRecords through the summary sink with a
// resolver over the synthetic file, in the 10:00 minute; a3 has none.
func seedGeography(e geoEngine) func(t *testing.T, site store.Store) httpapi.MetricsSource {
	return func(t *testing.T, site store.Store) httpapi.MetricsSource {
		ctx := context.Background()
		sum := e.open(t, site)
		for _, st := range []store.Store{site, sum} {
			for _, id := range []string{"a1", "a2", "a3"} {
				if _, err := st.Agents().Get(ctx, id); err == nil {
					continue
				}
				if _, err := st.Agents().Create(ctx, store.NewAgent{ID: id, Name: id, URL: "http://" + id + ".test:5000"}); err != nil {
					t.Fatal(err)
				}
			}
		}
		res := geo.New(geo.Options{Path: geotest.WriteCity(t, t.TempDir(), geoNetworks...)})
		if !res.Status().Loaded {
			t.Fatalf("synthetic file not loaded: %+v", res.Status())
		}
		sk := &sink.Sink{Store: sum.Summaries(), Locate: res, Now: func() time.Time { return metricsStart.Add(time.Minute) }}
		for _, agent := range []string{"a1", "a2"} {
			b := &ingest.Batch{AgentID: agent}
			for i, c := range geoRecords[agent] {
				rec := map[string]any{"format": "json", "downstreamStatus": 200, "serviceName": "svc",
					"timestamp": metricsStart.Add(time.Duration(i) * time.Second).Format("2006-01-02T15:04:05.000Z")}
				if c.host != nil {
					rec["clientHost"] = *c.host
				}
				if c.addr != nil {
					rec["clientAddr"] = *c.addr
				}
				raw, _ := json.Marshal(rec)
				b.Records = append(b.Records, ingest.Record{Offset: int64(i + 1), Record: raw})
			}
			n := int64(len(b.Records))
			err := sum.Ingest().Commit(ctx, store.IngestBatch{AgentID: agent, Progress: []store.IngestProgress{{Source: "access", Generation: 1, Offset: n, Seq: n}}},
				func(ctx context.Context, tx store.Tx) error { return sk.Apply(ctx, tx, b) })
			if err != nil {
				t.Fatal(err)
			}
		}
		assertNoAddressesStored(t, sum)
		return metricsSource{Service: &analytics.Service{Summaries: sum.Summaries(), Gaps: sum.Ingest().Gaps}, agents: sum.Agents()}
	}
}

// assertNoAddressesStored reads every stored summary row and fails when
// any client address of the records is in it.
func assertNoAddressesStored(t *testing.T, st store.Store) {
	t.Helper()
	for _, level := range store.Levels {
		rows, err := st.Summaries().Range(context.Background(), level, []string{"a1", "a2", "a3"},
			metricsStart.Add(-48*time.Hour), metricsStart.Add(48*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) == 0 {
			t.Fatalf("no %s summaries stored", level)
		}
		for _, r := range rows {
			for _, cs := range geoRecords {
				for _, c := range cs {
					for _, v := range []*string{c.host, c.addr} {
						if v == nil {
							continue
						}
						for part := range strings.SplitSeq(*v, ",") {
							part = strings.TrimSpace(part)
							if len(part) > 3 && bytes.Contains(r.Payload, []byte(part)) {
								t.Fatalf("%s summary of %s holds the client address %q: %s", level, r.AgentID, part, r.Payload)
							}
						}
					}
				}
			}
		}
	}
}

func countriesPath(top int, agents ...string) string {
	q := url.Values{"from": {"2026-01-02T10:00:00.000Z"}, "to": {"2026-01-02T10:05:00.000Z"}}
	for _, a := range agents {
		q.Add("agentId", a)
	}
	if top > 0 {
		q.Set("top", strconv.Itoa(top))
	}
	return "/api/v1/geography/countries?" + q.Encode()
}

func countries(t *testing.T, x *site, cookies []*http.Cookie, path string) (int, gen.GeographyCountries, []byte) {
	t.Helper()
	w := x.do(t, http.MethodGet, path, nil, cookies)
	var out gen.GeographyCountries
	if w.Code == http.StatusOK {
		matchesSchema(t, "GeographyCountries", w.Body.Bytes())
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s: %v", w.Body, err)
		}
	}
	return w.Code, out, w.Body.Bytes()
}

// TestGeographyTotalsMatchOracle ingests the synthetic records through
// the summary sink on SQLite and PostgreSQL and compares the countries
// operation's per-country, private, unknown and total counts with the
// oracle, for each agent alone and both combined, whatever top is.
func TestGeographyTotalsMatchOracle(t *testing.T) {
	for _, e := range geoEngines() {
		t.Run(e.name, func(t *testing.T) {
			x := newSite(t, siteOptions{metrics: seedGeography(e)})
			admin := x.signIn(t, adminName, adminPassword)
			for _, agents := range [][]string{{"a1"}, {"a2"}, {"a1", "a2"}} {
				want := oracle(agents...)
				var all int64
				for _, n := range want {
					all += n
				}
				for _, top := range []int{1, 2, 100} {
					code, c, body := countries(t, x, admin, countriesPath(top, agents...))
					if code != http.StatusOK {
						t.Fatalf("%v top=%d = %d %s", agents, top, code, body)
					}
					if requests(t, c.Totals.Requests) != all || requests(t, c.Totals.PrivateRequests) != want["private"] ||
						requests(t, c.Totals.UnknownRequests) != want["unknown"] {
						t.Fatalf("%v top=%d totals %s, oracle %v", agents, top, body, want)
					}
					sum := requests(t, c.Totals.PrivateRequests) + requests(t, c.Totals.UnknownRequests) + requests(t, c.OtherRequests)
					for i, it := range c.Items {
						if want[it.CountryCode] != it.Requests {
							t.Fatalf("%v top=%d: %s has %d, oracle %d", agents, top, it.CountryCode, it.Requests, want[it.CountryCode])
						}
						if i > 0 && (c.Items[i-1].Requests < it.Requests ||
							c.Items[i-1].Requests == it.Requests && c.Items[i-1].CountryCode > it.CountryCode) {
							t.Fatalf("%v top=%d: items not largest first: %s", agents, top, body)
						}
						sum += it.Requests
					}
					if sum != all || len(c.Items) > top {
						t.Fatalf("%v top=%d: countries, private, unknown and other add up to %d, total %d (%s)", agents, top, sum, all, body)
					}
					if top == 100 && requests(t, c.OtherRequests) != 0 {
						t.Fatalf("%v: other %d with every country listed", agents, requests(t, c.OtherRequests))
					}
					// Summaries keep countries only: no place, and no
					// coordinates the location data did not give.
					if len(c.Locations) != 0 {
						t.Fatalf("%v: locations %s", agents, body)
					}
				}
			}
			sharedGeoFixture(t, x, admin, "aggregate-two-agents",
				"Requests by country over two agents, read from the stored summaries: per-country, private and unknown requests add up to the total, and every country is listed.",
				countriesPath(0, "a1", "a2"))
			sharedGeoFixture(t, x, admin, "aggregate-top-cut",
				"Requests by country with top=1: one country is listed and otherRequests holds the other known countries, so the totals do not change with top.",
				countriesPath(1, "a1", "a2"))
		})
	}
}

// TestGeographyMissingInputIsIncomplete: an agent with no ingested input
// answers null totals and an incomplete interval, never zeros.
func TestGeographyMissingInputIsIncomplete(t *testing.T) {
	x := newSite(t, siteOptions{metrics: seedGeography(geoEngines()[0])})
	admin := x.signIn(t, adminName, adminPassword)
	code, c, body := countries(t, x, admin, countriesPath(0, "a3"))
	if code != http.StatusOK || c.Interval.Complete || !c.Totals.Requests.IsNull() || !c.Totals.PrivateRequests.IsNull() ||
		!c.Totals.UnknownRequests.IsNull() || !c.OtherRequests.IsNull() || len(c.Items) != 0 {
		t.Fatalf("a3 = %d %s", code, body)
	}
	// a1 is covered for its first minute only: counted, but incomplete.
	if code, c, body := countries(t, x, admin, countriesPath(0, "a1")); code != http.StatusOK || c.Interval.Complete {
		t.Fatalf("a1 over five minutes = %d %s, want incomplete", code, body)
	}
	sharedGeoFixture(t, x, admin, "aggregate-missing-input",
		"Requests by country for an agent with no ingested input in the interval: totals are null and the interval is not complete, never 0.",
		countriesPath(0, "a3"))
}

// TestGeographyDeniesUnassignedAgent: a viewer sees only the agents
// granted to them; naming any other agent refuses the whole request,
// and a viewer with no agents gets 403, never zeros.
func TestGeographyDeniesUnassignedAgent(t *testing.T) {
	x := newSite(t, siteOptions{metrics: seedGeography(geoEngines()[0])})
	admin := x.signIn(t, adminName, adminPassword)
	u := x.createUser(t, admin, userName, userPassword)
	viewer := x.signIn(t, userName, userPassword)

	for _, agents := range [][]string{nil, {"a1"}} {
		if code, _, body := countries(t, x, viewer, countriesPath(0, agents...)); code != http.StatusForbidden {
			t.Fatalf("viewer without agents, %v = %d %s, want 403", agents, code, body)
		}
	}
	x.patchUser(t, admin, u.Id, map[string]any{"agentAccess": map[string]any{"all": false, "agentIds": []string{"a1"}}})
	for _, agents := range [][]string{{"a2"}, {"a1", "a2"}, {"a1", "unknown-agent"}} {
		w := x.do(t, http.MethodGet, countriesPath(0, agents...), nil, viewer)
		if w.Code != http.StatusForbidden || errorOf(t, w).Error != "forbidden" {
			t.Fatalf("viewer of a1 naming %v = %d %s, want 403", agents, w.Code, w.Body)
		}
		if strings.Contains(w.Body.String(), "requests") {
			t.Fatalf("a refused read shows counts: %s", w.Body)
		}
	}
	// Without agentId the viewer gets a1 alone, which matches the oracle.
	want := oracle("a1")
	code, c, body := countries(t, x, viewer, countriesPath(0))
	if code != http.StatusOK || requests(t, c.Totals.PrivateRequests) != want["private"] ||
		requests(t, c.Totals.UnknownRequests) != want["unknown"] || requests(t, c.Totals.Requests) != int64(len(geoRecords["a1"])) {
		t.Fatalf("viewer of a1, every agent = %d %s, oracle %v", code, body, want)
	}
	if code, _, _ := countries(t, x, admin, countriesPath(0)); code != http.StatusOK {
		t.Fatalf("administrator, every agent = %d", code)
	}
	for _, bad := range []string{"&top=0", "&top=101", "&agentId=bad%20id"} {
		if w := x.do(t, http.MethodGet, countriesPath(0, "a1")+bad, nil, admin); w.Code != http.StatusBadRequest {
			t.Errorf("%s = %d, want 400", bad, w.Code)
		}
	}
	sharedGeoFixture(t, x, viewer, "aggregate-forbidden-agent",
		"Requests by country naming an agent the caller may not see next to one they may: the whole request is refused and no count is shown.",
		countriesPath(0, "a1", "a2"))
}

// geoFixture is a fixture in the shape api/fixtures/README.md describes.
type geoFixture struct {
	Description string `json:"description"`
	Request     struct {
		Method  string            `json:"method"`
		Path    string            `json:"path"`
		Query   map[string]any    `json:"query"`
		Headers map[string]string `json:"headers"`
	} `json:"request"`
	Response struct {
		Status int             `json:"status"`
		Body   json.RawMessage `json:"body"`
	} `json:"response"`
}

// sharedGeoFixture asks the server and compares its answer with the
// shared fixture api/fixtures/getGeographyCountries/<name>.json, which the
// web and mobile clients assert too (T17.3, T19.1); api/tools/
// check-fixtures.sh validates it against the contract. With
// -update-geo-fixtures it writes the fixture instead. An error's request
// ID varies per call and is the fixtures' placeholder.
func sharedGeoFixture(t *testing.T, x *site, cookies []*http.Cookie, name, description, path string) {
	t.Helper()
	w := x.do(t, http.MethodGet, path, nil, cookies)
	if w.Code == http.StatusOK {
		matchesSchema(t, "GeographyCountries", w.Body.Bytes())
	}
	body := placeholderRequestID(t, w.Body.Bytes())
	file := filepath.Join(streamcheck.APIDir(), "fixtures", "getGeographyCountries", name+".json")
	u, _ := url.Parse(path)
	if *updateGeoFixtures {
		var f geoFixture
		f.Description = description
		f.Request.Method = http.MethodGet
		f.Request.Path = u.Path
		f.Request.Query = map[string]any{}
		for k, v := range u.Query() {
			switch k {
			case "agentId":
				f.Request.Query[k] = v
			case "top":
				n, _ := strconv.Atoi(v[0])
				f.Request.Query[k] = n
			default:
				f.Request.Query[k] = v[0]
			}
		}
		f.Request.Headers = map[string]string{"Cookie": "tld_session=synthetic-session-0001"}
		f.Response.Status = w.Code
		f.Response.Body = body
		out, err := json.MarshalIndent(f, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, append(out, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("read the shared fixture: %v (run with -update-geo-fixtures to write it)", err)
	}
	var f geoFixture
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	if f.Response.Status != w.Code || f.Request.Path != u.Path {
		t.Fatalf("%s: status %d path %s, the server answers %d on %s", name, f.Response.Status, f.Request.Path, w.Code, u.Path)
	}
	if !sameJSON(f.Response.Body, body) {
		t.Fatalf("%s: the fixture's body\n%s\ndiffers from the server's answer\n%s", name, f.Response.Body, body)
	}
}

// placeholderRequestID replaces an error body's request ID with the
// fixtures' placeholder.
func placeholderRequestID(t *testing.T, b []byte) json.RawMessage {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatalf("not JSON: %s", b)
	}
	if _, ok := v["requestId"]; ok {
		v["requestId"] = "req-fixture-0001"
	}
	out, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func sameJSON(a, b []byte) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	xa, _ := json.Marshal(x)
	ya, _ := json.Marshal(y)
	return bytes.Equal(xa, ya)
}

// TestGeographyKeysMatchSummaries: the keys the geo package gives are
// the ones the summaries count, and neither reads as a country code.
func TestGeographyKeysMatchSummaries(t *testing.T) {
	if geo.CountryUnknown != analytics.Unknown || geo.CountryPrivate != analytics.Private {
		t.Fatalf("geo keys %q %q, analytics keys %q %q", geo.CountryUnknown, geo.CountryPrivate, analytics.Unknown, analytics.Private)
	}
	for _, k := range []string{geo.CountryUnknown, geo.CountryPrivate} {
		if geo.IsCountryCode(k) {
			t.Fatalf("%q reads as a country code", k)
		}
	}
}
