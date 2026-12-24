// Package geo locates client addresses for the dashboard. It owns GeoIP for
// the web app, the mobile app and the summaries alike, so they all follow
// the same rules.
//
// A Resolver answers from a local, read-only MMDB file when one is
// configured, with no network call for an address the file knows. Remote
// providers (T14.2) plug in behind it as a Remote and are asked only for
// public addresses the file does not know. A Chain of Providers is such a
// Remote: it is bounded, sends nothing unless providers are configured and
// sends nothing at start.
//
// The package holds no database driver.
package geo

import (
	"context"
	"errors"
	"log/slog"
	"net/netip"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// Location is what a database knows of an address. Fields it does not know
// are empty: a city is "" and coordinates are nil, never zero.
type Location struct {
	// CountryCode is the ISO 3166-1 alpha-2 code, upper-case.
	CountryCode string
	City        string
	Latitude    *float64
	Longitude   *float64
}

// Source says where a Location came from.
type Source string

// Sources of a Location. SourceNone means nothing located the address.
const (
	SourceNone   Source = ""
	SourceLocal  Source = "local"
	SourceRemote Source = "remote"
)

// Remote locates addresses the local file does not know (T14.2). found is
// false when it does not know the address either.
type Remote interface {
	Lookup(ctx context.Context, ip netip.Addr) (loc Location, found bool, err error)
}

// Status is the resolver's state for the status operation and readiness.
// Nothing in it names the file's path, so any signed-in role may see it;
// the path is only written to the server log.
type Status struct {
	// Configured is true when a local file is set.
	Configured bool
	// Loaded is true while a database is in memory. It stays true when a
	// later reload fails, since the last good copy keeps answering.
	Loaded bool
	// DatabaseType is the file's database_type, such as GeoLite2-City.
	DatabaseType string
	// BuiltAt is the file's build date; zero when it gives none.
	BuiltAt time.Time
	// Error is why the file could not be loaded or reloaded; "" when the
	// last attempt worked.
	Error string
	// Providers are the remote providers' counters, in order; none when
	// no provider is configured.
	Providers []ProviderStatus
}

// DefaultReloadInterval is how often Run looks for a replaced file.
const DefaultReloadInterval = time.Minute

// DefaultMaxFileBytes is the largest file the resolver reads into memory.
const DefaultMaxFileBytes = 512 << 20

// DefaultMaxRemoteLookups is the remote lookups one batch may make (v3
// GEOIP_LOOKUP_MAX_IPS).
const DefaultMaxRemoteLookups = 256

// BatchTimeout bounds the remote work of one LookupAll; addresses not
// answered by then stay unknown.
const BatchTimeout = 15 * time.Second

// Options configure a Resolver.
type Options struct {
	// Path is the local MMDB file; "" means none.
	Path string
	// ReloadInterval is how often Run checks the file; 0 means
	// DefaultReloadInterval.
	ReloadInterval time.Duration
	// MaxFileBytes caps the file's size; 0 means DefaultMaxFileBytes.
	MaxFileBytes int64
	// Remote is asked for public addresses the local file does not know;
	// nil asks nobody. When it has a Status() []ProviderStatus method, its
	// counters appear in Status.
	Remote Remote
	// MaxRemoteLookups caps how many addresses of one LookupAll batch go to
	// the Remote; the rest are unknown. 0 means DefaultMaxRemoteLookups.
	MaxRemoteLookups int
	// Workers is how many remote lookups of one batch run at once; 0 means
	// DefaultConcurrency.
	Workers int
	// Logger receives load and reload messages, which name the path.
	Logger *slog.Logger
}

// Resolver locates addresses. It is safe for concurrent use.
type Resolver struct {
	path     string
	interval time.Duration
	maxBytes int64
	remote   Remote
	maxRem   int
	workers  int
	log      *slog.Logger

	db atomic.Pointer[database]

	mu     sync.Mutex // serializes loads and guards status
	status Status
}

// New returns a resolver and loads the local file if one is set. A missing,
// unreadable or invalid file never fails: Status reports it and lookups go
// on without it.
func New(o Options) *Resolver {
	r := &Resolver{
		path:     o.Path,
		interval: o.ReloadInterval,
		maxBytes: o.MaxFileBytes,
		remote:   o.Remote,
		maxRem:   cmpInt(o.MaxRemoteLookups, DefaultMaxRemoteLookups),
		workers:  cmpInt(o.Workers, DefaultConcurrency),
		log:      o.Logger,
	}
	if r.interval <= 0 {
		r.interval = DefaultReloadInterval
	}
	if r.maxBytes <= 0 {
		r.maxBytes = DefaultMaxFileBytes
	}
	if r.log == nil {
		r.log = slog.New(slog.DiscardHandler)
	}
	r.status.Configured = r.path != ""
	r.Reload()
	return r
}

// Lookup locates ip. Private, loopback, link-local and other non-public
// addresses are never looked up anywhere. A public address the local file
// knows is answered from it alone; otherwise the Remote, if any, is asked.
// An address nobody knows returns SourceNone and no error.
func (r *Resolver) Lookup(ctx context.Context, ip netip.Addr) (Location, Source, error) {
	ip = ip.Unmap()
	if !ip.IsValid() || Private(ip) {
		return Location{}, SourceNone, nil
	}
	var localErr error
	if db := r.db.Load(); db != nil {
		loc, found, err := db.lookup(ip)
		if found {
			return loc, SourceLocal, nil
		}
		localErr = err
	}
	if r.remote != nil {
		loc, found, err := r.remote.Lookup(ctx, ip)
		if found {
			return loc, SourceRemote, nil
		}
		return Location{}, SourceNone, errors.Join(localErr, err)
	}
	return Location{}, SourceNone, localErr
}

// Answer is one address's result in a batch.
type Answer struct {
	Location Location
	Source   Source
	Err      error
}

// LookupAll locates a batch, in order. The local file answers what it
// can; at most MaxRemoteLookups of the other public addresses go to the
// Remote, Workers at a time, and the rest stay unknown.
func (r *Resolver) LookupAll(ctx context.Context, ips []netip.Addr) []Answer {
	out := make([]Answer, len(ips))
	var pending []int
	for i, ip := range ips {
		ip = ip.Unmap()
		if !ip.IsValid() || Private(ip) {
			continue
		}
		if db := r.db.Load(); db != nil {
			loc, found, err := db.lookup(ip)
			if found {
				out[i] = Answer{Location: loc, Source: SourceLocal}
				continue
			}
			out[i].Err = err
		}
		if r.remote != nil && len(pending) < r.maxRem {
			pending = append(pending, i)
		}
	}
	if len(pending) == 0 {
		return out
	}
	ctx, cancel := context.WithTimeout(ctx, BatchTimeout)
	defer cancel()
	work := make(chan int)
	var wg sync.WaitGroup
	for range min(r.workers, len(pending)) {
		wg.Go(func() {
			for i := range work {
				loc, found, err := r.remote.Lookup(ctx, ips[i].Unmap())
				if found {
					out[i] = Answer{Location: loc, Source: SourceRemote}
				} else {
					out[i].Err = errors.Join(out[i].Err, err)
				}
			}
		})
	}
	for _, i := range pending {
		work <- i
	}
	close(work)
	wg.Wait()
	return out
}

func cmpInt(a, b int) int {
	if a > 0 {
		return a
	}
	return b
}

// Private reports whether ip has no location: loopback, private,
// link-local, unspecified and multicast addresses.
func Private(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified()
}

// Status returns the resolver's state.
func (r *Resolver) Status() Status {
	r.mu.Lock()
	st := r.status
	r.mu.Unlock()
	if s, ok := r.remote.(interface{ Status() []ProviderStatus }); ok {
		if ps := s.Status(); len(ps) > 0 {
			st.Providers = ps
		}
	}
	return st
}

// Reload reads the file again when it changed since the last load, or was
// never loaded. A failed reload keeps the database already in memory. The
// file is only ever opened for reading; it is never written, renamed or
// removed.
func (r *Resolver) Reload() {
	if r.path == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	cur := r.db.Load()
	if cur != nil {
		if fi, err := os.Stat(r.path); err == nil && cur.sameFile(fi) {
			r.status.Error = ""
			return
		}
	}
	db, err := openDatabase(r.path, r.maxBytes)
	if err != nil {
		r.status.Error = err.Error()
		r.log.Warn("the GeoIP database could not be loaded", "path", r.path, "reason", err.Error(),
			"cause", errors.Unwrap(err), "keeps_previous", cur != nil)
		return
	}
	// Lookups that hold the previous copy finish with it; it is freed
	// once the last of them returns.
	r.db.Store(db)
	r.status.Loaded = true
	r.status.DatabaseType = db.typ
	r.status.BuiltAt = db.built
	r.status.Error = ""
	r.log.Info("GeoIP database loaded", "path", r.path, "database", db.typ, "built_at", db.built)
}

// Run checks the file every reload interval and loads it again when it was
// replaced, until ctx ends. It returns at once when no file is set.
func (r *Resolver) Run(ctx context.Context) {
	if r.path == "" {
		return
	}
	t := time.NewTicker(r.interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			r.Reload()
		}
	}
}
