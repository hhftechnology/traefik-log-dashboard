package geo

import (
	"context"
	"errors"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// countingRemote knows nothing, or what is in known, and counts requests.
type countingRemote struct {
	calls   atomic.Int64
	known   map[netip.Addr]Location
	err     error
	release chan struct{} // when set, each request waits for it
}

func (c *countingRemote) Lookup(ctx context.Context, ip netip.Addr) (Location, bool, error) {
	c.calls.Add(1)
	if c.release != nil {
		select {
		case <-c.release:
		case <-ctx.Done():
			return Location{}, false, ctx.Err()
		}
	}
	loc, ok := c.known[ip]
	return loc, ok, c.err
}

// fakeClock is a settable now for a cache.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (f *fakeClock) now() time.Time { f.mu.Lock(); defer f.mu.Unlock(); return f.t }
func (f *fakeClock) add(d time.Duration) {
	f.mu.Lock()
	f.t = f.t.Add(d)
	f.mu.Unlock()
}

func newCountingResolver(rem *countingRemote, o Options) (*Resolver, *fakeClock) {
	o.Remote = rem
	r := New(o)
	clk := &fakeClock{t: time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)}
	r.cache.now = clk.now
	return r, clk
}

// TestUnknownResultIsCachedAndNotRetried: an address no source knows is
// asked once within the unknown TTL, not on every refresh (#232), and
// asked again once the TTL has passed.
func TestUnknownResultIsCachedAndNotRetried(t *testing.T) {
	rem := &countingRemote{}
	r, clk := newCountingResolver(rem, Options{UnknownCacheTTL: 5 * time.Minute})
	ip := netip.MustParseAddr("203.0.113.5")
	for range 50 {
		if _, src, err := r.Lookup(context.Background(), ip); src != SourceNone || err != nil {
			t.Fatalf("lookup = %q %v", src, err)
		}
		clk.add(time.Second)
	}
	if n := rem.calls.Load(); n != 1 {
		t.Fatalf("provider requests within the unknown TTL = %d, want 1", n)
	}
	clk.add(5 * time.Minute)
	_, _, _ = r.Lookup(context.Background(), ip)
	if n := rem.calls.Load(); n != 2 {
		t.Fatalf("provider requests after the unknown TTL = %d, want 2", n)
	}
	if st := r.Status().Cache; st.Hits != 49 || st.Misses != 2 || st.Entries != 1 {
		t.Fatalf("cache stats = %+v", st)
	}
}

func TestFoundResultKeptForPositiveTTL(t *testing.T) {
	ip := netip.MustParseAddr("2001:db8::7")
	rem := &countingRemote{known: map[netip.Addr]Location{ip: {CountryCode: "DE"}}}
	r, clk := newCountingResolver(rem, Options{CacheTTL: time.Hour, UnknownCacheTTL: time.Minute})
	for range 10 {
		loc, src, err := r.Lookup(context.Background(), ip)
		if err != nil || src != SourceRemote || loc.CountryCode != "DE" {
			t.Fatalf("lookup = %+v %q %v", loc, src, err)
		}
		clk.add(5 * time.Minute)
	}
	if n := rem.calls.Load(); n != 1 {
		t.Fatalf("requests within the TTL = %d, want 1", n)
	}
	clk.add(time.Hour)
	_, _, _ = r.Lookup(context.Background(), ip)
	if n := rem.calls.Load(); n != 2 {
		t.Fatalf("requests after the TTL = %d, want 2", n)
	}
}

func TestFailedLookupIsCachedAsUnknown(t *testing.T) {
	rem := &countingRemote{err: errors.New("provider down")}
	r, _ := newCountingResolver(rem, Options{})
	ip := netip.MustParseAddr("203.0.113.6")
	for range 20 {
		_, _, _ = r.Lookup(context.Background(), ip)
	}
	if n := rem.calls.Load(); n != 1 {
		t.Fatalf("requests to a failing provider = %d, want 1", n)
	}
}

// TestConcurrentMissesShareOneRequest: callers that miss the same address
// at once wait for one request.
func TestConcurrentMissesShareOneRequest(t *testing.T) {
	ip := netip.MustParseAddr("203.0.113.8")
	rem := &countingRemote{known: map[netip.Addr]Location{ip: {CountryCode: "FR"}}, release: make(chan struct{})}
	r, _ := newCountingResolver(rem, Options{})
	const callers = 50
	var wg sync.WaitGroup
	errs := make(chan error, callers)
	for range callers {
		wg.Go(func() {
			loc, _, err := r.Lookup(context.Background(), ip)
			if err == nil && loc.CountryCode != "FR" {
				err = errors.New("wrong country " + loc.CountryCode)
			}
			errs <- err
		})
	}
	deadline := time.Now().Add(10 * time.Second)
	for rem.calls.Load() < 1 || r.cache.waiting.Load() < callers-1 {
		if time.Now().After(deadline) {
			t.Fatalf("calls %d, waiting %d", rem.calls.Load(), r.cache.waiting.Load())
		}
		time.Sleep(time.Millisecond)
	}
	close(rem.release)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if n := rem.calls.Load(); n != 1 {
		t.Fatalf("provider requests = %d, want 1", n)
	}
}

// TestCancelledLookupIsNotCached: a request that gives up neither hides the
// address nor fails the callers that were waiting for it.
func TestCancelledLookupIsNotCached(t *testing.T) {
	ip := netip.MustParseAddr("203.0.113.9")
	rem := &countingRemote{known: map[netip.Addr]Location{ip: {CountryCode: "NL"}}, release: make(chan struct{})}
	r, _ := newCountingResolver(rem, Options{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() {
		_, _, err := r.Lookup(ctx, ip)
		done <- err
	}()
	for rem.calls.Load() < 1 {
		time.Sleep(time.Millisecond)
	}
	waiter := make(chan string)
	go func() {
		loc, _, _ := r.Lookup(context.Background(), ip)
		waiter <- loc.CountryCode
	}()
	for r.cache.waiting.Load() < 1 {
		time.Sleep(time.Millisecond)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled lookup = %v", err)
	}
	close(rem.release)
	if c := <-waiter; c != "NL" {
		t.Fatalf("waiter got %q, want NL", c)
	}
	if n := rem.calls.Load(); n != 2 {
		t.Fatalf("requests = %d, want 2", n)
	}
}

// TestNonPublicAddressesMakeNoProviderRequest: private, special and
// configured internal addresses never reach a provider (#207, #123).
func TestNonPublicAddressesMakeNoProviderRequest(t *testing.T) {
	tab := loadAddressTable(t)
	internal, err := ParseInternalRanges(joinRanges(tab.InternalRanges))
	if err != nil {
		t.Fatal(err)
	}
	rem := &countingRemote{}
	r, _ := newCountingResolver(rem, Options{Internal: internal})
	want := int64(0)
	for _, row := range tab.Rows {
		addr, err := Normalize(row.Input)
		if err != nil {
			continue
		}
		_, src, _ := r.Lookup(context.Background(), addr)
		switch row.Class {
		case ClassPublic:
			want++
			_, _, _ = r.Lookup(context.Background(), addr) // cached
		default:
			if src != SourcePrivate {
				t.Errorf("%q: source %q, want private", row.Input, src)
			}
		}
	}
	// Public rows normalize to fewer distinct addresses than rows.
	if n := rem.calls.Load(); n == 0 || n > want {
		t.Fatalf("provider requests = %d, want 1 to %d", n, want)
	}
	before := rem.calls.Load()
	for _, s := range []string{"198.51.100.23", "2001:db8:ffff::42", "10.0.0.1", "100.64.0.1", "fd00::1", "::1"} {
		_, _, _ = r.Lookup(context.Background(), netip.MustParseAddr(s))
	}
	if n := rem.calls.Load(); n != before {
		t.Fatalf("non-public lookups made %d provider requests", n-before)
	}
}

// TestCacheSizeIsBounded: 100,000 addresses never grow the cache past its
// maximum, and the oldest go first.
func TestCacheSizeIsBounded(t *testing.T) {
	const maxEntries = 1000
	c := NewCache(time.Hour, time.Minute, maxEntries)
	lookup := func(context.Context) (Location, Source, error) { return Location{CountryCode: "DE"}, SourceLocal, nil }
	base := netip.MustParseAddr("2001:db8::").As16()
	addrAt := func(i int) netip.Addr {
		a := base
		a[13], a[14], a[15] = byte(i>>16), byte(i>>8), byte(i)
		return netip.AddrFrom16(a)
	}
	for i := range 100_000 {
		_, _, _ = c.Do(context.Background(), addrAt(i), lookup)
		if n := c.Stats().Entries; n > maxEntries {
			t.Fatalf("after %d addresses the cache holds %d, max %d", i+1, n, maxEntries)
		}
	}
	calls := 0
	counting := func(context.Context) (Location, Source, error) { calls++; return Location{}, SourceNone, nil }
	_, _, _ = c.Do(context.Background(), addrAt(99_999), counting) // newest: still cached
	_, _, _ = c.Do(context.Background(), addrAt(0), counting)      // oldest: evicted
	if calls != 1 {
		t.Fatalf("lookups = %d, want 1 (only the evicted address)", calls)
	}
}

func TestReloadClearsCache(t *testing.T) {
	c := NewCache(0, 0, 0)
	_, _, _ = c.Do(context.Background(), netip.MustParseAddr("203.0.113.1"),
		func(context.Context) (Location, Source, error) { return Location{}, SourceNone, nil })
	if c.Stats().Entries != 1 || c.Stats().MaxEntries != DefaultCacheMaxEntries {
		t.Fatalf("stats = %+v", c.Stats())
	}
	c.Clear()
	if c.Stats().Entries != 0 {
		t.Fatalf("after Clear: %+v", c.Stats())
	}
}

// TestLookupAllUsesCache: the batch path classifies and caches as Lookup
// does. Unknown answers are kept, a repeated address makes one request,
// and an address past the batch's remote budget is not cached, so a later
// batch asks for it.
func TestLookupAllUsesCache(t *testing.T) {
	rem := &countingRemote{}
	r, _ := newCountingResolver(rem, Options{MaxRemoteLookups: 3, Internal: []netip.Prefix{netip.MustParsePrefix("198.51.100.0/24")}})
	a, b, c := netip.MustParseAddr("203.0.113.1"), netip.MustParseAddr("203.0.113.2"), netip.MustParseAddr("203.0.113.3")
	batch := []netip.Addr{a, b, a, c, netip.MustParseAddr("10.0.0.1"), netip.MustParseAddr("198.51.100.9"), netip.MustParseAddr("::ffff:203.0.113.1")}
	got := r.LookupAll(context.Background(), batch)
	if got[4].Source != SourcePrivate || got[5].Source != SourcePrivate {
		t.Fatalf("private answers = %+v %+v", got[4], got[5])
	}
	if n := rem.calls.Load(); n != 2 {
		t.Fatalf("first batch made %d requests, want 2 (a once, b; c past the budget)", n)
	}
	_ = r.LookupAll(context.Background(), batch)
	if n := rem.calls.Load(); n != 3 {
		t.Fatalf("second batch made %d requests in all, want 3 (only c)", n)
	}
	_ = r.LookupAll(context.Background(), batch)
	if n := rem.calls.Load(); n != 3 {
		t.Fatalf("third batch made %d requests in all, want 3", n)
	}
	if st := r.Status().Cache; st.Entries != 3 {
		t.Fatalf("cache = %+v, want 3 entries", st)
	}
}
