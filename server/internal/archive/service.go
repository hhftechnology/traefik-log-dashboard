package archive

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// Status names, as the API spells them.
const (
	StatusOff       = "off"
	StatusRecording = "recording"
	StatusFull      = "full"
	StatusLowDisk   = "low_disk"
	StatusFailing   = "failing"
)

// Reserve defaults: free space kept for the dashboard's own state on the
// SQLite volume, the larger of a tenth of the volume and 256 MiB. The
// archive stops writing before free space falls to it, and readiness
// reports pressure once free space is within PressureMargin of it.
const (
	ReserveMin      = 256 << 20
	ReserveFraction = 10
	PressureMargin  = 1.25
)

// failingFor is how long a failed archive write keeps the status failing.
const failingFor = time.Minute

// DiskFunc reports the free and total bytes of the volume that holds the
// store; ok is false when it cannot tell (PostgreSQL's disk, which the
// server does not see).
type DiskFunc func() (free, total uint64, ok bool)

// State is what the archive holds and does now.
type State struct {
	Status  string
	Records int64
	Bytes   int64
	// Dropped counts records not archived since start because the archive
	// was full, low on disk or failing.
	Dropped        int64
	Oldest, Newest time.Time // zero when it holds none
	// Reserve and Free are known on SQLite only (HasDisk).
	HasDisk       bool
	Reserve, Free uint64
	Purging       bool
}

// Service holds the archive's settings and state for the sink, the
// cleaner and the API. Start it before ingestion begins.
type Service struct {
	Store    store.Archive
	Settings *SettingsStore
	// Disk is nil on PostgreSQL.
	Disk   DiskFunc
	Now    func() time.Time
	Logger *slog.Logger

	cur     atomic.Pointer[Settings]
	used    atomic.Int64 // bytes, kept close to the store's count; resynced by every cleanup
	dropped atomic.Int64
	purge   atomic.Int64 // records up to this ID are being purged; 0: none
	failed  atomic.Int64 // unix ms of the last failed write; 0: none
	full    atomic.Bool  // records were dropped for lack of room since the last cleanup
	wake    chan struct{}
	mu      sync.Mutex // serializes settings changes and purge requests
	key     *cursorKey
	disk    diskCache
}

type diskCache struct {
	mu          sync.Mutex
	at          time.Time
	free, total uint64
	ok          bool
}

type purgeMarker struct {
	ThroughID int64 `json:"throughId"`
}

// Start reads the settings, the stored byte count and any unfinished
// purge.
func (s *Service) Start(ctx context.Context) error {
	s.wake = make(chan struct{}, 1)
	k := newCursorKey()
	s.key = &k
	set, err := s.Settings.Get(ctx)
	if err != nil {
		return err
	}
	s.cur.Store(&set)
	u, err := s.Store.Usage(ctx)
	if err != nil {
		return err
	}
	s.used.Store(u.Bytes)
	raw, err := s.Settings.Store.Get(ctx, PurgeKey)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return err
	default:
		var m purgeMarker
		if json.Unmarshal(raw, &m) == nil && m.ThroughID > 0 {
			s.purge.Store(m.ThroughID)
		}
	}
	return nil
}

func (s *Service) now() time.Time {
	if s.Now == nil {
		return time.Now().UTC()
	}
	return s.Now().UTC()
}

func (s *Service) log() *slog.Logger {
	if s.Logger == nil {
		return slog.New(slog.DiscardHandler)
	}
	return s.Logger
}

// Current returns the settings in effect.
func (s *Service) Current() Settings {
	if p := s.cur.Load(); p != nil {
		return *p
	}
	return Defaults
}

// Update changes the settings and applies them to the next ingest batch.
func (s *Service) Update(ctx context.Context, p Patch) (Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	set, err := s.Settings.Update(ctx, p)
	if err != nil {
		return Settings{}, err
	}
	s.cur.Store(&set)
	s.Wake()
	return set, nil
}

// Wake asks the cleaner to run soon.
func (s *Service) Wake() {
	if s.wake == nil {
		return
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Purge deletes every record archived so far, in the background. The
// request is stored, so a restart resumes it; records archived after it
// are kept.
func (s *Service) Purge(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	through, err := s.Store.MaxID(ctx)
	if err != nil {
		return err
	}
	if through == 0 {
		return nil
	}
	through = max(through, s.purge.Load())
	raw, err := json.Marshal(purgeMarker{ThroughID: through})
	if err != nil {
		return err
	}
	if err := s.Settings.Store.Set(ctx, PurgeKey, raw); err != nil {
		return err
	}
	s.purge.Store(through)
	s.Wake()
	return nil
}

// diskSpace returns the volume's free and total bytes, read at most once
// a second.
func (s *Service) diskSpace() (free, total uint64, ok bool) {
	if s.Disk == nil {
		return 0, 0, false
	}
	c := &s.disk
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	if c.at.IsZero() || now.Sub(c.at) >= time.Second {
		c.free, c.total, c.ok = s.Disk()
		c.at = now
	}
	return c.free, c.total, c.ok
}

// Clock returns the service's time now.
func (s *Service) Clock() time.Time { return s.now() }

// Log returns the service's logger.
func (s *Service) Log() *slog.Logger { return s.log() }

// Used returns the bytes the archive holds, as the sink counts them.
func (s *Service) Used() int64 { return s.used.Load() }

// Added counts bytes the sink archived.
func (s *Service) Added(bytes int64) { s.used.Add(bytes) }

// Dropped counts records the sink could not archive for lack of room, and
// asks the cleaner to make some.
func (s *Service) Dropped(n int) {
	s.dropped.Add(int64(n))
	s.Wake()
}

// Full counts records the sink dropped because the byte budget had no
// room left for them; the archive is full until a cleanup makes room.
func (s *Service) Full(n int) {
	s.full.Store(true)
	s.Dropped(n)
}

// Failed counts records whose write failed; the status is failing for a
// minute.
func (s *Service) Failed(n int) {
	s.failed.Store(s.now().UnixMilli())
	s.dropped.Add(int64(n))
}

// Admission says whether a batch may be archived now under set:
// StatusRecording, or why not.
func (s *Service) Admission(set Settings) string { return s.admission(set) }

// Reserve is the free space kept for the dashboard's own state on a
// volume of total bytes.
func Reserve(total uint64) uint64 {
	return max(total/ReserveFraction, ReserveMin)
}

// admission says whether a batch may be archived now, and the status when
// it may not.
func (s *Service) admission(set Settings) string {
	if !set.Enabled {
		return StatusOff
	}
	if free, total, ok := s.diskSpace(); ok && free <= Reserve(total) {
		return StatusLowDisk
	}
	if s.full.Load() || s.used.Load() >= set.MaxBytes {
		return StatusFull
	}
	return StatusRecording
}

// State reports what the archive holds and does now.
func (s *Service) State(ctx context.Context) (State, error) {
	u, err := s.Store.Usage(ctx)
	if err != nil {
		return State{}, err
	}
	set := s.Current()
	st := State{Records: u.Records, Bytes: u.Bytes, Dropped: s.dropped.Load(), Oldest: u.Oldest, Newest: u.Newest,
		Purging: s.purge.Load() > 0, Status: s.status(set)}
	if free, total, ok := s.diskSpace(); ok {
		st.HasDisk, st.Free, st.Reserve = true, free, Reserve(total)
	}
	return st, nil
}

func (s *Service) status(set Settings) string {
	st := s.admission(set)
	if st == StatusRecording {
		if at := s.failed.Load(); at != 0 && s.now().Sub(time.UnixMilli(at)) < failingFor {
			return StatusFailing
		}
	}
	return st
}

// Status is the archive's status now, without reading the store.
func (s *Service) Status() string { return s.status(s.Current()) }

// Pressure returns why readiness should report the archive, or nil: free
// space close to the reserve, writes failing, or no room left. A full
// byte budget is normal rotation and not reported.
func (s *Service) Pressure() error {
	set := s.Current()
	if !set.Enabled {
		return nil
	}
	switch s.status(set) {
	case StatusLowDisk:
		return errors.New("archive paused: free space is at the reserve kept for the dashboard's state")
	case StatusFailing:
		return errors.New("archive writes are failing; analytics go on")
	}
	if free, total, ok := s.diskSpace(); ok && float64(free) <= float64(Reserve(total))*PressureMargin {
		return errors.New("free space is close to the reserve kept for the dashboard's state; the archive stops there")
	}
	return nil
}
