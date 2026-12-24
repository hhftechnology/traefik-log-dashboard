package geo

import (
	"container/list"
	"context"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"
)

// Cache defaults, as in v3: found places for an hour, unknown ones for five
// minutes, at most 10,000 addresses.
const (
	DefaultCacheTTL        = time.Hour
	DefaultUnknownCacheTTL = 5 * time.Minute
	DefaultCacheMaxEntries = 10_000
)

// CacheStats are the cache's counters for the GeoIP status.
type CacheStats struct {
	Entries    int
	MaxEntries int
	Hits       uint64
	Misses     uint64
}

// result is one lookup's answer as the cache keeps it.
type result struct {
	loc Location
	src Source
	err error
}

type cacheEntry struct {
	addr    netip.Addr
	res     result
	expires time.Time
	elem    *list.Element
}

// flight is a lookup in progress; callers for the same address wait on it.
type flight struct {
	done      chan struct{}
	res       result
	cancelled bool // the looking-up caller's context ended; nothing was kept
}

// Cache remembers lookups by address. An unknown answer is kept too, for a
// shorter time, so an address no source knows is not asked again on every
// refresh (#232). Concurrent misses for one address share one lookup. When
// full, the oldest entry goes first. It is safe for concurrent use.
type Cache struct {
	ttl, unknownTTL time.Duration
	max             int
	now             func() time.Time

	mu       sync.Mutex
	entries  map[netip.Addr]*cacheEntry
	order    *list.List // oldest first
	inflight map[netip.Addr]*flight

	hits, misses atomic.Uint64
	waiting      atomic.Int64 // callers sharing another's lookup; for tests
}

// NewCache returns a cache; a zero or negative value takes its default.
func NewCache(ttl, unknownTTL time.Duration, maxEntries int) *Cache {
	if ttl <= 0 {
		ttl = DefaultCacheTTL
	}
	if unknownTTL <= 0 {
		unknownTTL = DefaultUnknownCacheTTL
	}
	if maxEntries <= 0 {
		maxEntries = DefaultCacheMaxEntries
	}
	return &Cache{
		ttl: ttl, unknownTTL: unknownTTL, max: maxEntries, now: time.Now,
		entries: map[netip.Addr]*cacheEntry{}, order: list.New(), inflight: map[netip.Addr]*flight{},
	}
}

// Do returns the cached answer for addr, or runs lookup once and keeps its
// answer. A found place is kept for the TTL; an unknown place or a failed
// lookup for the unknown TTL. A lookup cut short by its caller's context is
// not kept, so a cancelled request never hides an address.
func (c *Cache) Do(ctx context.Context, addr netip.Addr,
	lookup func(context.Context) (Location, Source, error)) (Location, Source, error) {
	c.mu.Lock()
	if res, ok := c.fresh(addr); ok {
		c.mu.Unlock()
		c.hits.Add(1)
		return res.loc, res.src, res.err
	}
	c.misses.Add(1)
	for {
		f, ok := c.inflight[addr]
		if !ok {
			break
		}
		c.mu.Unlock()
		c.waiting.Add(1)
		select {
		case <-f.done:
		case <-ctx.Done():
			c.waiting.Add(-1)
			return Location{}, SourceNone, ctx.Err()
		}
		c.waiting.Add(-1)
		if !f.cancelled {
			return f.res.loc, f.res.src, f.res.err
		}
		// The caller that looked it up gave up; look it up again.
		c.mu.Lock()
	}
	f := &flight{done: make(chan struct{})}
	c.inflight[addr] = f
	c.mu.Unlock()

	loc, src, err := lookup(ctx)
	f.res = result{loc, src, err}

	c.mu.Lock()
	delete(c.inflight, addr)
	if ctx.Err() != nil {
		f.cancelled = true
	} else {
		c.store(addr, f.res)
	}
	c.mu.Unlock()
	close(f.done)
	return loc, src, err
}

// get returns a fresh answer for addr and counts a hit; a miss is not
// counted, since the caller goes on to put or Do.
func (c *Cache) get(addr netip.Addr) (result, bool) {
	c.mu.Lock()
	res, ok := c.fresh(addr)
	c.mu.Unlock()
	if ok {
		c.hits.Add(1)
	}
	return res, ok
}

// put keeps an answer found without Do and counts the miss.
func (c *Cache) put(addr netip.Addr, res result) {
	c.misses.Add(1)
	c.mu.Lock()
	c.store(addr, res)
	c.mu.Unlock()
}

// fresh returns addr's entry when it has not expired, and drops it when it
// has; c.mu is held.
func (c *Cache) fresh(addr netip.Addr) (result, bool) {
	e, ok := c.entries[addr]
	if !ok {
		return result{}, false
	}
	if c.now().Before(e.expires) {
		return e.res, true
	}
	c.remove(e)
	return result{}, false
}

// store keeps res for addr, a found place for the TTL and anything else for
// the unknown TTL; c.mu is held.
func (c *Cache) store(addr netip.Addr, res result) {
	ttl := c.ttl
	if res.src == SourceNone || res.err != nil {
		ttl = c.unknownTTL
	}
	if old, ok := c.entries[addr]; ok {
		c.remove(old)
	}
	for len(c.entries) >= c.max {
		c.remove(c.order.Front().Value.(*cacheEntry))
	}
	e := &cacheEntry{addr: addr, res: res, expires: c.now().Add(ttl)}
	e.elem = c.order.PushBack(e)
	c.entries[addr] = e
}

// remove drops e; c.mu is held.
func (c *Cache) remove(e *cacheEntry) {
	c.order.Remove(e.elem)
	delete(c.entries, e.addr)
}

// Clear drops every entry, for example once a new database is loaded.
// Lookups in flight still finish and keep their answers.
func (c *Cache) Clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	clear(c.entries)
	c.order.Init()
}

// Stats returns the cache's size and counters.
func (c *Cache) Stats() CacheStats {
	c.mu.Lock()
	n := len(c.entries)
	c.mu.Unlock()
	return CacheStats{Entries: n, MaxEntries: c.max, Hits: c.hits.Load(), Misses: c.misses.Load()}
}
