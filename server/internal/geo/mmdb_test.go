package geo_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/geo"
)

// httpRemote stands in for a remote provider (T14.2): it asks a local
// httptest server, which counts requests, and never finds anything.
type httpRemote struct{ url string }

func (h httpRemote) Lookup(ctx context.Context, ip netip.Addr) (geo.Location, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.url+"/"+ip.String(), nil)
	if err != nil {
		return geo.Location{}, false, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return geo.Location{}, false, err
	}
	_ = resp.Body.Close()
	return geo.Location{}, false, nil
}

func countingServer(t *testing.T) (*httptest.Server, *atomic.Int64) {
	var n atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

func TestLocalMMDBHitMakesNoExternalCall(t *testing.T) {
	path := writeFixture(t, t.TempDir(), "city.mmdb", "GeoLite2-City", cityFixture()...)
	srv, requests := countingServer(t)
	r := geo.New(geo.Options{Path: path, Remote: httpRemote{srv.URL}})

	for _, a := range []string{"192.0.2.10", "2001:db8::1", "::ffff:192.0.2.10"} {
		loc, src, err := r.Lookup(context.Background(), netip.MustParseAddr(a))
		if err != nil || src != geo.SourceLocal || loc.CountryCode == "" {
			t.Fatalf("%s = %+v %q %v, want a local hit", a, loc, src, err)
		}
	}
	if n := requests.Load(); n != 0 {
		t.Fatalf("local hits made %d remote requests, want 0", n)
	}

	// The remote is wired: an address the file does not know reaches it.
	if _, src, err := r.Lookup(context.Background(), netip.MustParseAddr("203.0.113.7")); err != nil || src != geo.SourceNone {
		t.Fatalf("miss = %q %v", src, err)
	}
	if n := requests.Load(); n != 1 {
		t.Fatalf("a miss made %d remote requests, want 1", n)
	}
	// Private addresses go nowhere, even when the file has them.
	if _, src, _ := r.Lookup(context.Background(), netip.MustParseAddr("10.1.2.3")); src != geo.SourcePrivate || requests.Load() != 1 {
		t.Fatalf("private address = %q, %d remote requests", src, requests.Load())
	}
}

func TestAbsentLocalFileIsReportedNotFatal(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "GeoLite2-City.mmdb")
	r := geo.New(geo.Options{Path: path})

	st := r.Status()
	if !st.Configured || st.Loaded || st.Error == "" {
		t.Fatalf("status = %+v, want configured, not loaded, with an error", st)
	}
	if strings.Contains(st.Error, dir) || strings.Contains(st.Error, "GeoLite2-City.mmdb") {
		t.Fatalf("status error names the path: %q", st.Error)
	}
	if loc, src, err := r.Lookup(context.Background(), netip.MustParseAddr("192.0.2.10")); err != nil || src != geo.SourceNone || loc != (geo.Location{}) {
		t.Fatalf("lookup without a file = %+v %q %v", loc, src, err)
	}

	// The file appearing later is picked up by the next reload.
	writeFixture(t, dir, "GeoLite2-City.mmdb", "GeoLite2-City", cityFixture()...)
	r.Reload()
	if st := r.Status(); !st.Loaded || st.Error != "" {
		t.Fatalf("after the file appeared: %+v", st)
	}
}

func TestLocalLookup(t *testing.T) {
	path := writeFixture(t, t.TempDir(), "city.mmdb", "GeoLite2-City", cityFixture()...)
	r := geo.New(geo.Options{Path: path})
	cases := []struct {
		name, addr    string
		src           geo.Source
		country, city string
		coords        bool
		lat, lon      float64
	}{
		{"IPv4 hit", "192.0.2.10", geo.SourceLocal, "DE", "Berlin", true, 52.52, 13.405},
		{"IPv4-mapped IPv6 hit", "::ffff:192.0.2.200", geo.SourceLocal, "DE", "Berlin", true, 52.52, 13.405},
		{"IPv6 hit", "2001:db8:1::42", geo.SourceLocal, "FR", "Paris", true, 48.8566, 2.3522},
		{"no coordinates", "198.51.100.5", geo.SourceLocal, "US", "Springfield", false, 0, 0},
		{"no city", "198.51.100.200", geo.SourceLocal, "GB", "", true, 51.5, -0.12},
		{"IPv4 miss", "203.0.113.9", geo.SourceNone, "", "", false, 0, 0},
		{"IPv6 miss", "2001:db9::1", geo.SourceNone, "", "", false, 0, 0},
		{"private", "10.0.0.1", geo.SourcePrivate, "", "", false, 0, 0},
		{"loopback", "::1", geo.SourcePrivate, "", "", false, 0, 0},
		{"link-local", "fe80::1", geo.SourcePrivate, "", "", false, 0, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			loc, src, err := r.Lookup(context.Background(), netip.MustParseAddr(c.addr))
			if err != nil {
				t.Fatal(err)
			}
			if src != c.src || loc.CountryCode != c.country || loc.City != c.city {
				t.Fatalf("= %+v %q, want %s %q from %q", loc, src, c.country, c.city, c.src)
			}
			if !c.coords {
				if loc.Latitude != nil || loc.Longitude != nil {
					t.Fatalf("coordinates %v %v, want none", loc.Latitude, loc.Longitude)
				}
				return
			}
			if loc.Latitude == nil || loc.Longitude == nil || *loc.Latitude != c.lat || *loc.Longitude != c.lon {
				t.Fatalf("coordinates %v %v, want %v %v", loc.Latitude, loc.Longitude, c.lat, c.lon)
			}
		})
	}
}

func TestStatusReportsTypeAndBuildDate(t *testing.T) {
	path := writeFixture(t, t.TempDir(), "city.mmdb", "GeoLite2-City", cityFixture()...)
	st := geo.New(geo.Options{Path: path}).Status()
	if !st.Configured || !st.Loaded || st.DatabaseType != "GeoLite2-City" || !st.BuiltAt.Equal(fixtureBuilt) || st.Error != "" {
		t.Fatalf("status = %+v", st)
	}
	if st := geo.New(geo.Options{}).Status(); st.Configured || st.Loaded || st.Error != "" {
		t.Fatalf("no file set: %+v", st)
	}
}

func TestGeoLite2AndIPinfoLiteAgreeOnCountry(t *testing.T) {
	dir := t.TempDir()
	city := geo.New(geo.Options{Path: writeFixture(t, dir, "city.mmdb", "GeoLite2-City", cityFixture()...)})
	lite := geo.New(geo.Options{Path: writeFixture(t, dir, "lite.mmdb", "ipinfo lite.mmdb",
		ipinfoLite("192.0.2.0/24", "de"), ipinfoLite("2001:db8::/32", "FR"))})
	if st := lite.Status(); !st.Loaded || st.DatabaseType != "ipinfo lite.mmdb" {
		t.Fatalf("lite status = %+v", st)
	}
	for _, a := range []string{"192.0.2.10", "2001:db8::1"} {
		ip := netip.MustParseAddr(a)
		c, _, err1 := city.Lookup(context.Background(), ip)
		l, src, err2 := lite.Lookup(context.Background(), ip)
		if err1 != nil || err2 != nil || src != geo.SourceLocal || c.CountryCode != l.CountryCode || l.CountryCode == "" {
			t.Fatalf("%s: city %+v, lite %+v %q (%v, %v)", a, c, l, src, err1, err2)
		}
		if l.City != "" || l.Latitude != nil || l.Longitude != nil {
			t.Fatalf("%s: IPinfo Lite gave more than a country: %+v", a, l)
		}
	}
}

func TestBadFilesAreReportedNotFatal(t *testing.T) {
	dir := t.TempDir()
	corrupt := filepath.Join(dir, "corrupt.mmdb")
	if err := os.WriteFile(corrupt, bytes.Repeat([]byte("not an mmdb "), 64), 0o644); err != nil {
		t.Fatal(err)
	}
	big := writeFixture(t, dir, "big.mmdb", "GeoLite2-City", cityFixture()...)
	for _, c := range []struct {
		name string
		o    geo.Options
		want string
	}{
		{"corrupt", geo.Options{Path: corrupt}, "not a valid MMDB"},
		{"directory", geo.Options{Path: dir}, "not a regular file"},
		{"too large", geo.Options{Path: big, MaxFileBytes: 64}, "larger than"},
	} {
		t.Run(c.name, func(t *testing.T) {
			st := geo.New(c.o).Status()
			if st.Loaded || !strings.Contains(st.Error, c.want) || strings.Contains(st.Error, dir) {
				t.Fatalf("status = %+v, want %q", st, c.want)
			}
		})
	}
}

func TestReadOnlyDirectory(t *testing.T) {
	dir := t.TempDir()
	path := writeFixture(t, dir, "city.mmdb", "GeoLite2-City", cityFixture()...)
	before := fileState(t, dir)
	if err := os.Chmod(path, 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

	r := geo.New(geo.Options{Path: path})
	if st := r.Status(); !st.Loaded {
		t.Fatalf("read-only file: %+v", st)
	}
	for range 3 {
		r.Reload()
		if _, src, err := r.Lookup(context.Background(), netip.MustParseAddr("192.0.2.1")); err != nil || src != geo.SourceLocal {
			t.Fatalf("lookup = %q %v", src, err)
		}
	}
	if after := fileState(t, dir); after != before {
		t.Fatalf("the folder changed:\nbefore %s\nafter  %s", before, after)
	}
}

// fileState lists a folder's names, sizes and content hashes.
func fileState(t *testing.T, dir string) string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&b, "%s %d %x; ", e.Name(), len(data), sha256.Sum256(data))
	}
	return b.String()
}

func TestReloadKeepsLastGoodCopy(t *testing.T) {
	dir := t.TempDir()
	path := writeFixture(t, dir, "city.mmdb", "GeoLite2-City", cityFixture()...)
	r := geo.New(geo.Options{Path: path})

	replace(t, path, bytes.Repeat([]byte{0xff}, 256))
	r.Reload()
	st := r.Status()
	if !st.Loaded || !strings.Contains(st.Error, "not a valid MMDB") || st.DatabaseType != "GeoLite2-City" {
		t.Fatalf("after a bad replacement: %+v", st)
	}
	if loc, _, _ := r.Lookup(context.Background(), netip.MustParseAddr("192.0.2.1")); loc.CountryCode != "DE" {
		t.Fatalf("lookup after a bad replacement = %+v", loc)
	}

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	r.Reload()
	if st := r.Status(); !st.Loaded || !strings.Contains(st.Error, "does not exist") {
		t.Fatalf("after removal: %+v", st)
	}
	if loc, _, _ := r.Lookup(context.Background(), netip.MustParseAddr("192.0.2.1")); loc.CountryCode != "DE" {
		t.Fatalf("lookup after removal = %+v", loc)
	}
}

// replace swaps the file for new content the way updaters do: write
// beside it, then rename over it, so the path names a new file.
func replace(t *testing.T, path string, data []byte) {
	t.Helper()
	tmp := path + ".new"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
}

func TestReplacedFileDuringLookups(t *testing.T) {
	dir := t.TempDir()
	path := writeFixture(t, dir, "city.mmdb", "GeoLite2-City", cityFixture()...)
	r := geo.New(geo.Options{Path: path, ReloadInterval: 5 * time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Go(func() { r.Run(ctx) })

	var sawNew atomic.Bool
	var bad atomic.Value
	for range 8 {
		wg.Go(func() {
			ip := netip.MustParseAddr("192.0.2.77")
			for ctx.Err() == nil {
				// Not ctx: the end of the test is no failed lookup.
				loc, src, err := r.Lookup(context.Background(), ip)
				switch {
				case err != nil || src != geo.SourceLocal:
					bad.Store(fmt.Sprintf("%q %v", src, err))
				case loc.CountryCode == "NL":
					sawNew.Store(true)
				case loc.CountryCode != "DE":
					bad.Store("country " + loc.CountryCode)
				}
			}
		})
	}
	time.Sleep(20 * time.Millisecond)
	replace(t, path, buildFixture(t, "GeoLite2-City", geoIP2("192.0.2.0/24", "NL", "Amsterdam", 52.37, 4.89)))
	deadline := time.Now().Add(5 * time.Second)
	for !sawNew.Load() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	wg.Wait()
	if v := bad.Load(); v != nil {
		t.Fatalf("a lookup during the swap went wrong: %v", v)
	}
	if !sawNew.Load() {
		t.Fatal("the replaced file was never loaded")
	}
	if st := r.Status(); !st.Loaded || st.Error != "" {
		t.Fatalf("status = %+v", st)
	}
}
