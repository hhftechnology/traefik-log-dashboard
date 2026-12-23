package state

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"sync"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/agent/pkg/logs"
)

// Checkpoint file format.
const (
	// CheckpointFileName is the checkpoint file inside the agent's v4 state
	// directory.
	CheckpointFileName = "checkpoints.json"
	// CheckpointFormatVersion is the format this build reads and writes. A
	// file with any other version is left as it is.
	CheckpointFormatVersion = 1

	// ReaderDashboardIngest is the named durable reader the dashboard's
	// ingest will use.
	ReaderDashboardIngest = "dashboard-ingest"

	// DefaultFlushInterval is how often pending checkpoints are written.
	DefaultFlushInterval = time.Second

	checkpointLockName = "checkpoints.lock"
	checkpointTempGlob = "checkpoints-*.tmp"
	checkpointFileMode = 0o600
	checkpointDirMode  = 0o700
	maxRetryDelay      = 30 * time.Second
)

// Checkpoint states reported in the status payload.
const (
	CheckpointStateOK      = "ok"
	CheckpointStateCorrupt = "checkpoint_corrupt"
	CheckpointStateFailing = "checkpoint_write_failing"
)

var (
	// ErrCheckpointCorrupt is returned by Get and Commit when the checkpoint
	// file could not be read or has an unknown version. The file is left as
	// it is and no reader with durable progress may start.
	ErrCheckpointCorrupt = errors.New("checkpoint file is unreadable or has an unknown version and was left as it is")
	// ErrOffsetBackwards is returned when a commit would move a reader's
	// offset back within one file generation.
	ErrOffsetBackwards = errors.New("checkpoint offset may not move backwards within a file generation")
	// ErrInvalidReader is returned for an empty or malformed reader ID.
	ErrInvalidReader = errors.New("reader ID must be 1-64 characters of a-z, 0-9 and -")
	// ErrCheckpointsClosed is returned after Close.
	ErrCheckpointsClosed = errors.New("checkpoints are closed")
	// ErrCheckpointLocked is returned by OpenCheckpoints when another
	// process holds the checkpoint file.
	ErrCheckpointLocked = errors.New("another agent process is using this state directory")
)

var readerIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// Source identifies one generation of one log file: path, device, inode and
// the generation counter readers assign when a file is replaced.
type Source = logs.RecordSource

// Checkpoint is the durable progress of one named reader on one source.
type Checkpoint struct {
	Reader string `json:"reader"`
	Source Source `json:"source"`
	// Offset is the byte just past the last record the reader's consumer
	// has handled.
	Offset int64 `json:"offset"`
	// Records counts the records handled on this source.
	Records int64     `json:"records"`
	Updated time.Time `json:"updated"`
}

type checkpointKey struct {
	reader string
	source Source
}

type checkpointFile struct {
	Version     int          `json:"version"`
	Checkpoints []Checkpoint `json:"checkpoints"`
}

// CheckpointStatus is what the status payload reports. It never carries
// paths or error text, because the status endpoint needs no token.
type CheckpointStatus struct {
	State               string     `json:"state"`
	Checkpoints         int        `json:"checkpoints"`
	Pending             bool       `json:"pending"`
	LastFlushAt         *time.Time `json:"last_flush_at,omitempty"`
	ConsecutiveFailures int        `json:"consecutive_failures,omitempty"`
}

// CheckpointOptions configures OpenCheckpoints.
type CheckpointOptions struct {
	// Dir is the agent's v4 state directory. The file is Dir/checkpoints.json.
	Dir string
	// FlushInterval bounds how often the file is written. Zero means one
	// second.
	FlushInterval time.Duration
	// Now returns the current time. Nil means time.Now.
	Now func() time.Time

	// Test hooks.
	rename      func(oldpath, newpath string) error
	beforeWrite func()
	afterWrite  func(written map[checkpointKey]Checkpoint, err error)
}

type flushRequest struct {
	done chan error
}

// Checkpoints keeps each named reader's progress per source in memory and
// writes it to one file from a single goroutine. Commit never waits for the
// disk: it updates memory and wakes the writer, which coalesces updates and
// writes at most once per flush interval (sooner only for Flush). Each write
// goes to a fresh temp file that is synced, renamed over the file, and
// followed by a sync of the directory.
type Checkpoints struct {
	dir      string
	path     string
	interval time.Duration
	now      func() time.Time
	rename   func(string, string) error
	before   func()
	after    func(map[checkpointKey]Checkpoint, error)
	unlock   func()

	mu       sync.Mutex
	entries  map[checkpointKey]Checkpoint
	seq      uint64 // bumped by every change
	written  uint64 // seq of the last successful write
	corrupt  bool
	closed   bool
	lastOK   time.Time
	failures int

	wake     chan struct{} // capacity 1: coalesces commits
	flushReq chan flushRequest
	stop     chan struct{}
	done     chan struct{}
}

// OpenCheckpoints locks the checkpoint file for this process, loads it and
// starts the writer. A missing file starts empty. A file that cannot be
// parsed or has another version is never overwritten: the store opens in the
// corrupt state, Status reports it and every Get or Commit fails, so no
// durable reader starts. The error is non-nil only when the store cannot be
// used at all, for example when another process holds the lock.
func OpenCheckpoints(o CheckpointOptions) (*Checkpoints, error) {
	if o.Dir == "" {
		return nil, errors.New("checkpoints: state directory is not set")
	}
	interval := o.FlushInterval
	if interval <= 0 {
		interval = DefaultFlushInterval
	}
	now := o.Now
	if now == nil {
		now = time.Now
	}
	if err := os.MkdirAll(o.Dir, checkpointDirMode); err != nil {
		return nil, fmt.Errorf("checkpoints: create state directory: %w", err)
	}
	unlock, err := lockCheckpoints(filepath.Join(o.Dir, checkpointLockName))
	if err != nil {
		return nil, err
	}
	c := &Checkpoints{
		dir:      o.Dir,
		path:     filepath.Join(o.Dir, CheckpointFileName),
		interval: interval,
		now:      now,
		rename:   o.rename,
		before:   o.beforeWrite,
		after:    o.afterWrite,
		unlock:   unlock,
		entries:  make(map[checkpointKey]Checkpoint),
		wake:     make(chan struct{}, 1),
		flushReq: make(chan flushRequest),
		stop:     make(chan struct{}),
		done:     make(chan struct{}),
	}
	if c.rename == nil {
		c.rename = os.Rename
	}
	removeStaleTemps(o.Dir)
	if err := c.load(); err != nil {
		c.corrupt = true
	}
	go c.run()
	return c, nil
}

// Path returns the checkpoint file's path.
func (c *Checkpoints) Path() string { return c.path }

func (c *Checkpoints) load() error {
	data, err := os.ReadFile(c.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var f checkpointFile
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		return err
	}
	if f.Version != CheckpointFormatVersion {
		return fmt.Errorf("checkpoint format version %d is not %d", f.Version, CheckpointFormatVersion)
	}
	for _, cp := range f.Checkpoints {
		if !readerIDPattern.MatchString(cp.Reader) || cp.Offset < 0 || cp.Records < 0 {
			return errors.New("checkpoint entry is malformed")
		}
		c.entries[checkpointKey{cp.Reader, cp.Source}] = cp
	}
	return nil
}

// Get returns the reader's checkpoint for the source, if one was committed.
func (c *Checkpoints) Get(reader string, src Source) (Checkpoint, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.corrupt {
		return Checkpoint{}, false, ErrCheckpointCorrupt
	}
	cp, ok := c.entries[checkpointKey{reader, src}]
	return cp, ok, nil
}

// List returns every checkpoint of the reader, ordered by path and
// generation.
func (c *Checkpoints) List(reader string) ([]Checkpoint, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.corrupt {
		return nil, ErrCheckpointCorrupt
	}
	var out []Checkpoint
	for k, cp := range c.entries {
		if k.reader == reader {
			out = append(out, cp)
		}
	}
	sortCheckpoints(out)
	return out, nil
}

// Commit records that the reader's consumer has handled records up to
// offset on src. Call it only after the records were written to their
// client or acknowledged. consumed is the number of records handled since
// the previous commit. Commit returns at once; the writer persists it within
// one flush interval. Offsets never move backwards for one source; a new
// file generation is a different source.
func (c *Checkpoints) Commit(reader string, src Source, offset, consumed int64) error {
	if !readerIDPattern.MatchString(reader) {
		return ErrInvalidReader
	}
	if offset < 0 || consumed < 0 {
		return fmt.Errorf("checkpoints: offset %d and consumed %d must not be negative", offset, consumed)
	}
	c.mu.Lock()
	switch {
	case c.closed:
		c.mu.Unlock()
		return ErrCheckpointsClosed
	case c.corrupt:
		c.mu.Unlock()
		return ErrCheckpointCorrupt
	}
	k := checkpointKey{reader, src}
	cp, ok := c.entries[k]
	if ok && offset < cp.Offset {
		c.mu.Unlock()
		return ErrOffsetBackwards
	}
	if ok && offset == cp.Offset && consumed == 0 {
		c.mu.Unlock()
		return nil
	}
	cp = Checkpoint{Reader: reader, Source: src, Offset: offset, Records: cp.Records + consumed, Updated: c.now().UTC()}
	c.entries[k] = cp
	c.seq++
	c.mu.Unlock()
	c.notify()
	return nil
}

// Forget drops the reader's checkpoint for src, for example once a rotated
// file is gone.
func (c *Checkpoints) Forget(reader string, src Source) error {
	c.mu.Lock()
	switch {
	case c.closed:
		c.mu.Unlock()
		return ErrCheckpointsClosed
	case c.corrupt:
		c.mu.Unlock()
		return ErrCheckpointCorrupt
	}
	k := checkpointKey{reader, src}
	if _, ok := c.entries[k]; !ok {
		c.mu.Unlock()
		return nil
	}
	delete(c.entries, k)
	c.seq++
	c.mu.Unlock()
	c.notify()
	return nil
}

func (c *Checkpoints) notify() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// Flush writes pending checkpoints now and waits until they are durable or
// ctx ends.
func (c *Checkpoints) Flush(ctx context.Context) error {
	req := flushRequest{done: make(chan error, 1)}
	select {
	case c.flushReq <- req:
	case <-c.done:
		return ErrCheckpointsClosed
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-req.done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Close flushes, stops the writer and releases the lock. Commits after Close
// fail. Close is safe to call more than once.
func (c *Checkpoints) Close(ctx context.Context) error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.mu.Unlock()
	err := c.Flush(ctx)
	close(c.stop)
	<-c.done
	c.unlock()
	return err
}

// Status reports the store's state without paths or error text.
func (c *Checkpoints) Status() CheckpointStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := CheckpointStatus{State: CheckpointStateOK, Checkpoints: len(c.entries), Pending: c.seq != c.written}
	switch {
	case c.corrupt:
		s.State = CheckpointStateCorrupt
		s.Pending = false
	case c.failures > 0:
		s.State = CheckpointStateFailing
		s.ConsecutiveFailures = c.failures
	}
	if !c.lastOK.IsZero() {
		t := c.lastOK
		s.LastFlushAt = &t
	}
	return s
}

// run is the only goroutine that touches the file.
func (c *Checkpoints) run() {
	defer close(c.done)
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	armed := false
	var lastWrite time.Time
	retry := time.Duration(0)

	arm := func(d time.Duration) {
		if armed {
			return
		}
		timer.Reset(max(d, 0))
		armed = true
	}
	disarm := func() {
		if armed && !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		armed = false
	}
	write := func() error {
		lastWrite = time.Now()
		err := c.writeOnce()
		switch {
		case err == nil:
			retry = 0
		case retry == 0:
			retry = c.interval
		default:
			retry = min(retry*2, maxRetryDelay)
		}
		return err
	}
	next := func(err error) {
		if err != nil {
			arm(retry)
		} else if c.pending() {
			arm(time.Until(lastWrite.Add(c.interval)))
		}
	}

	for {
		select {
		case <-c.wake:
			if retry == 0 {
				arm(time.Until(lastWrite.Add(c.interval)))
			}
		case <-timer.C:
			armed = false
			if c.pending() {
				next(write())
			}
		case req := <-c.flushReq:
			disarm()
			var err error
			if c.pending() {
				err = write()
			}
			req.done <- err
			next(err)
		case <-c.stop:
			disarm()
			return
		}
	}
}

func (c *Checkpoints) pending() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.corrupt && c.seq != c.written
}

func (c *Checkpoints) writeOnce() error {
	c.mu.Lock()
	seq := c.seq
	snapshot := make(map[checkpointKey]Checkpoint, len(c.entries))
	list := make([]Checkpoint, 0, len(c.entries))
	for k, cp := range c.entries {
		snapshot[k] = cp
		list = append(list, cp)
	}
	c.mu.Unlock()

	sortCheckpoints(list)
	data, err := json.MarshalIndent(checkpointFile{Version: CheckpointFormatVersion, Checkpoints: list}, "", "  ")
	if err == nil {
		data = append(data, '\n')
		if c.before != nil {
			c.before()
		}
		err = c.replace(data)
	}

	c.mu.Lock()
	if err == nil {
		c.written = seq
		c.failures = 0
		c.lastOK = c.now().UTC()
	} else {
		c.failures++
	}
	c.mu.Unlock()
	if c.after != nil {
		c.after(snapshot, err)
	}
	return err
}

// replace writes data to a fresh temp file, syncs it, renames it over the
// checkpoint file and syncs the directory. On error the old file stays and
// the temp file is removed.
func (c *Checkpoints) replace(data []byte) (err error) {
	f, err := os.CreateTemp(c.dir, checkpointTempGlob)
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() {
		if err != nil {
			_ = os.Remove(tmp)
		}
	}()
	if err = f.Chmod(checkpointFileMode); err != nil {
		_ = f.Close()
		return err
	}
	if _, err = f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = c.rename(tmp, c.path); err != nil {
		return err
	}
	return syncDir(c.dir)
}

// removeStaleTemps removes temp files a crash left between create and
// rename. They are this store's own files and never hold the only copy.
func removeStaleTemps(dir string) {
	matches, _ := filepath.Glob(filepath.Join(dir, checkpointTempGlob))
	for _, m := range matches {
		_ = os.Remove(m)
	}
}

func sortCheckpoints(list []Checkpoint) {
	sort.Slice(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if a.Reader != b.Reader {
			return a.Reader < b.Reader
		}
		if a.Source.Path != b.Source.Path {
			return a.Source.Path < b.Source.Path
		}
		if a.Source.Generation != b.Source.Generation {
			return a.Source.Generation < b.Source.Generation
		}
		if a.Source.Device != b.Source.Device {
			return a.Source.Device < b.Source.Device
		}
		return a.Source.Inode < b.Source.Inode
	})
}
