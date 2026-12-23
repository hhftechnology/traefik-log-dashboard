package logs

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Follower defaults. Each can be changed in FollowOptions.
const (
	DefaultPollInterval     = 500 * time.Millisecond
	DefaultDrainTimeout     = 5 * time.Second
	DefaultMaxFollowedFiles = 32
	DefaultFollowBatchLines = 1000
)

// Gap reasons.
const (
	// GapRotated: the file was truncated in place (copy-truncate) before the
	// follower read all of it, and no rotated copy holding the rest was found.
	GapRotated = "rotated"
	// GapRotatedWhileStopped: the file was replaced while no follower ran and
	// the old file was not found next to it.
	GapRotatedWhileStopped = "rotated_while_stopped"
	// GapIncompleteLine: a rotated file ended with bytes that never became a
	// complete line.
	GapIncompleteLine = "incomplete_line"
)

// Follow states reported per path.
const (
	FollowStateFollowing = "following"
	FollowStateWaiting   = "waiting"
	FollowStateDraining  = "draining"
)

// tailCheckBytes is how many bytes before the read offset are compared on
// each poll, to notice a file truncated and refilled past that offset. It
// spans several lines, since the ends of lines written in the same second
// are often alike.
const tailCheckBytes = 4096

// Gap says that bytes of a source generation were not delivered.
type Gap struct {
	Reason string `json:"reason"`
	// From is the first byte not delivered. To is the end of the missing
	// range, exclusive, or -1 when the end is unknown.
	From int64 `json:"from"`
	To   int64 `json:"to"`
}

// FollowBatch is what the follower hands to its consumer: complete lines of
// one source generation, or one gap. Once the consumer has handled the
// lines, it commits End for Source (state.Checkpoints.Commit).
type FollowBatch struct {
	Source RecordSource
	Lines  []Line
	// End is the offset after the last line or skipped line of the batch.
	End int64
	Gap *Gap
}

// ResumePoint is a reader's committed progress on one source generation, as
// state.Checkpoints.List returns it.
type ResumePoint struct {
	Source RecordSource
	Offset int64
}

// FollowOptions configures a Follower.
type FollowOptions struct {
	// Paths are the configured files and directories. A file is followed by
	// its path, through rotation and while it is missing. A directory is read
	// for files whose names end in ".log".
	Paths          []string
	PollInterval   time.Duration
	DrainTimeout   time.Duration
	MaxFiles       int
	BatchLines     int
	ReadCompressed bool
	// Resume holds the reader's committed checkpoints.
	Resume []ResumePoint

	// Test hooks.
	now  func() time.Time
	open func(string) (followFile, error)
}

// FollowSourceStatus describes one followed path.
type FollowSourceStatus struct {
	Path   string       `json:"path"`
	State  string       `json:"state"`
	Source RecordSource `json:"source"`
	Offset int64        `json:"offset"`
}

// FollowStatus is a snapshot of the follower.
type FollowStatus struct {
	Sources []FollowSourceStatus `json:"sources"`
	// Excess counts files found beyond MaxFiles; they are not read.
	Excess int `json:"excess"`
	// CompressedPending counts compressed files not read yet.
	CompressedPending int `json:"compressed_pending"`
}

type followFile interface {
	io.ReaderAt
	io.Closer
	Stat() (os.FileInfo, error)
}

type fileKey struct{ dev, ino uint64 }

type generation struct {
	f    followFile
	fi   os.FileInfo
	key  fileKey
	src  RecordSource
	off  int64
	tail []byte
}

type tracked struct {
	path       string
	gen        int64
	resume     *ResumePoint
	cur, old   *generation
	drainSince time.Time
}

// Follower reads log files by path through rename, copy-truncate,
// replacement and late creation. It only ever opens files for reading. One
// Follower serves one reader and shares nothing with others: it holds at
// most one open descriptor per followed file, plus one while a rotated file
// is drained and one compressed file at a time.
type Follower struct {
	o       FollowOptions
	files   map[string]*tracked
	order   []string
	held    map[fileKey]bool // files open as some path's generation
	gzDone  map[fileKey]bool
	gzQueue []string
	// gzRead holds the compressed files to read: those found at the first
	// poll. Files compressed later hold lines already read from the live
	// file.
	gzRead  map[fileKey]bool
	started bool
	excess  int

	mu     sync.Mutex
	status FollowStatus
}

// NewFollower prepares a follower; Run starts it.
func NewFollower(o FollowOptions) *Follower {
	if o.PollInterval <= 0 {
		o.PollInterval = DefaultPollInterval
	}
	if o.DrainTimeout <= 0 {
		o.DrainTimeout = DefaultDrainTimeout
	}
	if o.MaxFiles <= 0 {
		o.MaxFiles = DefaultMaxFollowedFiles
	}
	if o.BatchLines <= 0 {
		o.BatchLines = DefaultFollowBatchLines
	}
	if o.now == nil {
		o.now = time.Now
	}
	if o.open == nil {
		o.open = func(p string) (followFile, error) { return os.Open(p) } // read-only
	}
	return &Follower{o: o, files: map[string]*tracked{}, held: map[fileKey]bool{},
		gzDone: map[fileKey]bool{}, gzRead: map[fileKey]bool{}}
}

// Run polls until ctx ends or emit fails, then closes every file. emit is
// called from Run's goroutine only; a batch counts as delivered once emit
// returns nil.
func (fl *Follower) Run(ctx context.Context, emit func(FollowBatch) error) error {
	defer fl.Close()
	t := time.NewTicker(fl.o.PollInterval)
	defer t.Stop()
	for {
		if err := fl.poll(ctx, emit); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
}

// Close closes every open file.
func (fl *Follower) Close() {
	for _, tr := range fl.files {
		fl.closeGen(tr.old)
		fl.closeGen(tr.cur)
		tr.old, tr.cur = nil, nil
	}
}

// Status returns a snapshot taken at the end of the last poll.
func (fl *Follower) Status() FollowStatus {
	fl.mu.Lock()
	defer fl.mu.Unlock()
	s := fl.status
	s.Sources = append([]FollowSourceStatus(nil), s.Sources...)
	return s
}

func (fl *Follower) poll(ctx context.Context, emit func(FollowBatch) error) error {
	fl.discover()
	for _, p := range fl.order {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := fl.step(fl.files[p], emit); err != nil {
			return err
		}
	}
	if err := fl.readCompressed(ctx, emit); err != nil {
		return err
	}
	fl.snapshot()
	return nil
}

// discover finds the paths to follow: configured files always, files in
// configured directories while they are there.
func (fl *Follower) discover() {
	var live, gz []string
	seen := map[string]bool{}
	add := func(p string) {
		if !seen[p] {
			seen[p] = true
			live = append(live, p)
		}
	}
	for _, spec := range fl.o.Paths {
		if fi, err := os.Stat(spec); err == nil && fi.IsDir() {
			entries, _ := os.ReadDir(spec)
			for _, e := range entries {
				name := e.Name()
				switch {
				case !e.Type().IsRegular():
				case strings.HasSuffix(name, ".log"):
					add(filepath.Join(spec, name))
				case fl.o.ReadCompressed && strings.HasSuffix(name, ".gz"):
					gz = append(gz, filepath.Join(spec, name))
				}
			}
			continue
		}
		add(spec)
		if fl.o.ReadCompressed {
			m, _ := filepath.Glob(globEscape(spec) + "*.gz")
			gz = append(gz, m...)
		}
	}
	fl.excess = 0
	if len(live) > fl.o.MaxFiles {
		fl.excess = len(live) - fl.o.MaxFiles
		live = live[:fl.o.MaxFiles]
	}
	keep := map[string]bool{}
	for _, p := range live {
		keep[p] = true
		if fl.files[p] == nil {
			fl.files[p] = fl.newTracked(p)
			fl.order = append(fl.order, p)
		}
	}
	// A path no longer found is followed until its file is drained, then
	// dropped.
	order := fl.order[:0]
	for _, p := range fl.order {
		if tr := fl.files[p]; !keep[p] && tr.cur == nil && tr.old == nil {
			delete(fl.files, p)
			continue
		}
		order = append(order, p)
	}
	fl.order = order
	sort.Strings(gz)
	fl.gzQueue = gz
}

func (fl *Follower) newTracked(p string) *tracked {
	tr := &tracked{path: p}
	for i := range fl.o.Resume {
		rp := fl.o.Resume[i]
		if rp.Source.Path == p && (tr.resume == nil || rp.Source.Generation > tr.resume.Source.Generation) {
			tr.resume = &rp
		}
	}
	if tr.resume != nil {
		tr.gen = tr.resume.Source.Generation
	}
	return tr
}

// step polls one path.
func (fl *Follower) step(tr *tracked, emit func(FollowBatch) error) error {
	fi, err := os.Stat(tr.path)
	exists := err == nil && fi.Mode().IsRegular()
	if tr.cur != nil && (!exists || !os.SameFile(tr.cur.fi, fi)) {
		if err := fl.startDrain(tr, emit); err != nil {
			return err
		}
	}
	if exists && tr.cur == nil {
		if err := fl.openCurrent(tr, fi, emit); err != nil {
			return err
		}
	}
	if tr.old != nil {
		size, _ := fileSize(tr.old.f)
		if err := fl.read(tr.old, size, emit); err != nil {
			return err
		}
		// The writer has moved to the new file, or the drain time is up.
		if (tr.cur != nil && fi.Size() > 0) || fl.o.now().Sub(tr.drainSince) >= fl.o.DrainTimeout {
			if err := fl.finishDrain(tr, emit); err != nil {
				return err
			}
		}
	}
	if tr.cur == nil || tr.old != nil {
		return nil
	}
	size, err := fileSize(tr.cur.f)
	if err != nil {
		return nil
	}
	if size < tr.cur.off || !tailMatches(tr.cur) {
		if err := fl.truncated(tr, emit); err != nil {
			return err
		}
	}
	return fl.read(tr.cur, size, emit)
}

// openCurrent opens the file now at tr.path as a new generation, or resumes
// the reader's checkpoint when it is the same file.
func (fl *Follower) openCurrent(tr *tracked, fi os.FileInfo, emit func(FollowBatch) error) error {
	if key := keyOf(fi); key != (fileKey{}) && fl.held[key] {
		fl.takeOver(tr, key)
		return nil
	}
	f, err := fl.o.open(tr.path)
	if err != nil {
		return nil // stays waiting; tried again next poll
	}
	if fi2, err := f.Stat(); err == nil {
		fi = fi2
	}
	key := keyOf(fi)
	g := &generation{f: f, fi: fi, key: key}
	rp := tr.resume
	tr.resume = nil
	var gerr error
	switch {
	case rp == nil:
	case sameKey(rp.Source, key) && fi.Size() >= rp.Offset:
		g.src, g.off = rp.Source, rp.Offset
	case sameKey(rp.Source, key):
		gerr = emitGap(emit, rp.Source, GapRotated, rp.Offset, -1)
	default:
		gerr = fl.drainMoved(tr, rp, emit)
	}
	if gerr != nil {
		_ = f.Close()
		tr.resume = rp
		return gerr
	}
	if g.src == (RecordSource{}) {
		tr.gen++
		g.src = RecordSource{Path: tr.path, Device: key.dev, Inode: key.ino, Generation: tr.gen}
	}
	if key != (fileKey{}) {
		fl.held[key] = true
	}
	g.tail = readTail(g.f, g.off)
	tr.cur = g
	return nil
}

// takeOver moves a file that another path holds (renamed from one followed
// name to another, in a directory) to tr, keeping its descriptor and offset
// so nothing is read twice.
func (fl *Follower) takeOver(tr *tracked, key fileKey) {
	for _, other := range fl.files {
		for _, slot := range []**generation{&other.cur, &other.old} {
			g := *slot
			if g == nil || g.key != key || other == tr {
				continue
			}
			*slot = nil
			tr.resume = nil
			tr.gen++
			g.src = RecordSource{Path: tr.path, Device: key.dev, Inode: key.ino, Generation: tr.gen}
			tr.cur = g
			return
		}
	}
}

// drainMoved looks for the file a checkpoint names next to its path (for
// example access.log.1 after a rename while no follower ran) and reads it
// from the checkpoint. Without it, the rest of that file is a gap.
func (fl *Follower) drainMoved(tr *tracked, rp *ResumePoint, emit func(FollowBatch) error) error {
	want := fileKey{rp.Source.Device, rp.Source.Inode}
	if want != (fileKey{}) {
		for _, p := range siblings(tr.path) {
			fi, err := os.Stat(p)
			if err != nil || keyOf(fi) != want || fi.Size() < rp.Offset {
				continue
			}
			f, err := fl.o.open(p)
			if err != nil {
				break
			}
			err = fl.readToEnd(&generation{f: f, fi: fi, key: want, src: rp.Source, off: rp.Offset}, emit)
			_ = f.Close()
			return err
		}
	}
	return emitGap(emit, rp.Source, GapRotatedWhileStopped, rp.Offset, -1)
}

func (fl *Follower) startDrain(tr *tracked, emit func(FollowBatch) error) error {
	if tr.old != nil {
		if err := fl.finishDrain(tr, emit); err != nil {
			return err
		}
	}
	tr.old, tr.cur = tr.cur, nil
	tr.drainSince = fl.o.now()
	return nil
}

// finishDrain reads the rotated file to its end and closes it.
func (fl *Follower) finishDrain(tr *tracked, emit func(FollowBatch) error) error {
	if err := fl.readToEnd(tr.old, emit); err != nil {
		return err
	}
	fl.closeGen(tr.old)
	tr.old = nil
	return nil
}

// readToEnd reads a file that is no longer written to its end; bytes after
// its last line are reported as a gap.
func (fl *Follower) readToEnd(g *generation, emit func(FollowBatch) error) error {
	size, err := fileSize(g.f)
	if err != nil {
		return nil
	}
	if err := fl.read(g, size, emit); err != nil {
		return err
	}
	if g.off < size {
		return emitGap(emit, g.src, GapIncompleteLine, g.off, size)
	}
	return nil
}

// truncated handles a file cut below the read offset on the same inode
// (copy-truncate). The rotated copy, when found, supplies the bytes the
// follower had not read; otherwise they are reported as a gap.
func (fl *Follower) truncated(tr *tracked, emit func(FollowBatch) error) error {
	g := tr.cur
	found, err := fl.readCopy(tr, g, emit)
	if err != nil {
		return err
	}
	if !found {
		if err := emitGap(emit, g.src, GapRotated, g.off, -1); err != nil {
			return err
		}
	}
	tr.gen++
	g.src = RecordSource{Path: tr.path, Device: g.key.dev, Inode: g.key.ino, Generation: tr.gen}
	g.off, g.tail = 0, nil
	return nil
}

// readCopy finds the copy logrotate made before truncating: a file next to
// the path, at least as long as the read offset, with the same bytes just
// before it. It reads the copy from the offset to its end as the old
// generation.
func (fl *Follower) readCopy(tr *tracked, g *generation, emit func(FollowBatch) error) (bool, error) {
	if g.off == 0 {
		return true, nil
	}
	if len(g.tail) == 0 {
		return false, nil
	}
	for _, p := range siblings(tr.path) {
		fi, err := os.Stat(p)
		if err != nil || fi.Size() < g.off || keyOf(fi) == g.key {
			continue
		}
		f, err := fl.o.open(p)
		if err != nil {
			continue
		}
		if !bytes.Equal(readTail(f, g.off), g.tail) {
			_ = f.Close()
			continue
		}
		err = fl.readToEnd(&generation{f: f, fi: fi, key: keyOf(fi), src: g.src, off: g.off}, emit)
		_ = f.Close()
		return err == nil, err
	}
	return false, nil
}

// read emits the complete lines of g between its offset and size.
func (fl *Follower) read(g *generation, size int64, emit func(FollowBatch) error) error {
	if size <= g.off {
		return nil
	}
	lr := NewLineReader(io.NewSectionReader(g.f, g.off, size-g.off), g.off, 0)
	return fl.emitLines(lr, g, emit)
}

func (fl *Follower) emitLines(lr *LineReader, g *generation, emit func(FollowBatch) error) error {
	for {
		lines := make([]Line, 0, 64)
		var rerr error
		for len(lines) < fl.o.BatchLines {
			line, err := lr.Next()
			if err != nil {
				rerr = err
				break
			}
			lines = append(lines, line)
		}
		if end := lr.Committed(); end > g.off {
			if err := emit(FollowBatch{Source: g.src, Lines: lines, End: end}); err != nil {
				return err
			}
			if g.fi != nil {
				g.tail = nextTail(g, lines, end)
			}
			g.off = end
		}
		if rerr != nil {
			return nil // io.EOF, or a read error tried again on the next poll
		}
	}
}

// readTail returns the bytes just before off, or nil.
func readTail(f io.ReaderAt, off int64) []byte {
	n := min(int64(tailCheckBytes), off)
	if n <= 0 {
		return nil
	}
	buf := make([]byte, n)
	if _, err := f.ReadAt(buf, off-n); err != nil {
		return nil
	}
	return buf
}

// nextTail returns the bytes before end as they were read. They are rebuilt
// from the lines, since reading them again could see a file already
// truncated and refilled. When lines were skipped for length, it falls back
// to reading the file.
func nextTail(g *generation, lines []Line, end int64) []byte {
	n := min(int64(tailCheckBytes), end)
	next := g.off
	buf := append([]byte(nil), g.tail...)
	for _, l := range lines {
		if l.Offset != next {
			return readTail(g.f, end)
		}
		buf = append(buf, l.Text...)
		switch l.Length - int64(len(l.Text)) {
		case 1:
			buf = append(buf, '\n')
		case 2:
			buf = append(buf, '\r', '\n')
		default:
			return readTail(g.f, end)
		}
		next = l.Offset + l.Length
	}
	if next != end || int64(len(buf)) < n {
		return readTail(g.f, end)
	}
	return buf[int64(len(buf))-n:]
}

// tailMatches reports whether the bytes before the offset are still those
// read, so a file truncated and refilled past the offset is noticed.
func tailMatches(g *generation) bool {
	return len(g.tail) == 0 || bytes.Equal(readTail(g.f, g.off), g.tail)
}

// readCompressed reads each compressed file once per file identity, one at a
// time, from the reader's checkpoint if it has one. Only files present at the
// first poll are read: a reader without checkpoints reads all of them, a
// reader with checkpoints only those it had started. Later files were
// compressed from lines this follower already read.
func (fl *Follower) readCompressed(ctx context.Context, emit func(FollowBatch) error) error {
	if !fl.started {
		fl.started = true
		for _, p := range fl.gzQueue {
			fi, err := os.Stat(p)
			if err != nil || keyOf(fi) == (fileKey{}) {
				continue
			}
			key := keyOf(fi)
			if len(fl.o.Resume) == 0 || fl.gzResume(key) != nil {
				fl.gzRead[key] = true
			}
		}
	}
	for _, p := range fl.gzQueue {
		if err := ctx.Err(); err != nil {
			return err
		}
		fi, err := os.Stat(p)
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		key := keyOf(fi)
		if !fl.gzRead[key] || fl.gzDone[key] {
			continue
		}
		src := RecordSource{Path: p, Device: key.dev, Inode: key.ino, Generation: 1}
		var from int64
		if rp := fl.gzResume(key); rp != nil {
			src, from = rp.Source, rp.Offset
		}
		done, err := fl.readGzip(p, src, from, emit)
		if err != nil {
			return err
		}
		if done {
			fl.gzDone[key] = true
		}
	}
	return nil
}

// gzResume returns the reader's checkpoint on a compressed file, found by
// identity since rotation renames compressed files.
func (fl *Follower) gzResume(key fileKey) *ResumePoint {
	var best *ResumePoint
	for i, rp := range fl.o.Resume {
		if sameKey(rp.Source, key) && strings.HasSuffix(rp.Source.Path, ".gz") && (best == nil || rp.Offset > best.Offset) {
			best = &fl.o.Resume[i]
		}
	}
	return best
}

func (fl *Follower) readGzip(p string, src RecordSource, from int64, emit func(FollowBatch) error) (bool, error) {
	f, err := fl.o.open(p)
	if err != nil {
		return false, nil
	}
	defer func() { _ = f.Close() }()
	size, err := fileSize(f)
	if err != nil {
		return false, nil
	}
	zr, err := gzip.NewReader(io.NewSectionReader(f, 0, size))
	if err != nil {
		return true, nil // not a gzip file: never read again
	}
	defer func() { _ = zr.Close() }()
	if n, err := io.CopyN(io.Discard, zr, from); err != nil || n < from {
		return true, nil // nothing left past the checkpoint
	}
	g := &generation{src: src, off: from}
	return true, fl.emitLines(NewLineReader(zr, from, 0), g, emit)
}

func (fl *Follower) closeGen(g *generation) {
	if g == nil {
		return
	}
	delete(fl.held, g.key)
	_ = g.f.Close()
}

func (fl *Follower) snapshot() {
	s := FollowStatus{Excess: fl.excess}
	for _, p := range fl.order {
		tr := fl.files[p]
		st := FollowSourceStatus{Path: p, State: FollowStateWaiting}
		switch {
		case tr.old != nil:
			st.State, st.Source, st.Offset = FollowStateDraining, tr.old.src, tr.old.off
		case tr.cur != nil:
			st.State, st.Source, st.Offset = FollowStateFollowing, tr.cur.src, tr.cur.off
		}
		s.Sources = append(s.Sources, st)
	}
	for _, p := range fl.gzQueue {
		if fi, err := os.Stat(p); err == nil && fl.gzRead[keyOf(fi)] && !fl.gzDone[keyOf(fi)] {
			s.CompressedPending++
		}
	}
	fl.mu.Lock()
	fl.status = s
	fl.mu.Unlock()
}

func emitGap(emit func(FollowBatch) error, src RecordSource, reason string, from, to int64) error {
	return emit(FollowBatch{Source: src, End: from, Gap: &Gap{Reason: reason, From: from, To: to}})
}

func fileSize(f followFile) (int64, error) {
	fi, err := f.Stat()
	if err != nil {
		return 0, err
	}
	return fi.Size(), nil
}

func sameKey(src RecordSource, k fileKey) bool {
	return src.Device == k.dev && src.Inode == k.ino
}

// siblings lists uncompressed files next to path whose names start with its
// name (access.log.1, access.log-20261223), where rotation moves it.
func siblings(path string) []string {
	m, _ := filepath.Glob(globEscape(path) + "?*")
	out := m[:0]
	for _, p := range m {
		if !strings.HasSuffix(p, ".gz") {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

func globEscape(p string) string {
	return strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`).Replace(p)
}

// SplitPaths splits a comma-separated list of paths, dropping blanks.
func SplitPaths(spec string) []string {
	var out []string
	for _, p := range strings.Split(spec, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// firstFile returns the first path of a list that is a regular file, or the
// first path.
func firstFile(spec string) string {
	paths := SplitPaths(spec)
	if len(paths) == 0 {
		return spec
	}
	for _, p := range paths {
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
			return p
		}
	}
	return paths[0]
}
