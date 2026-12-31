package logs

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Historical tail defaults (#198). A stream that attaches without a resume
// position first sends up to this many recent records, marked historical,
// then follows the file from where they end.
const (
	DefaultHistoryTailRecords = 5000
	MaxHistoryTailRecords     = 50000
)

// historyChunkBytes is how much a backward scan reads at a time.
const historyChunkBytes = 64 << 10

// TailWindow is the historical part of one followed file, fixed when a
// stream attaches: the records in [Start, Boundary) of Source. Live reading
// starts at Boundary, so the two parts neither overlap nor leave a gap.
type TailWindow struct {
	Source RecordSource
	// Start is where the oldest record of the tail begins.
	Start int64
	// Boundary is the offset just past the last complete line when the
	// stream attached. A line still being written then is read live.
	Boundary int64

	f *os.File
}

// PlanTail opens path, records its live boundary first, then finds where its
// last n records start by reading backwards in bounded chunks. Blank lines
// and lines over maxLine bytes (MaxLineBytes when <= 0) are not counted, as
// the line reader skips them. The source is generation 1 of the file now at
// path. Close the window once it has been read.
func PlanTail(path string, n, maxLine int) (*TailWindow, error) {
	f, err := os.Open(path) // read-only
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		_ = f.Close()
		return nil, fmt.Errorf("%s is not a regular file", filepath.Base(path))
	}
	key := keyOf(fi)
	w := &TailWindow{Source: RecordSource{Path: path, Device: key.dev, Inode: key.ino, Generation: 1}, f: f}
	if w.Boundary, err = LiveBoundary(f, fi.Size()); err != nil {
		_ = f.Close()
		return nil, err
	}
	if w.Start, err = TailStart(f, w.Boundary, n, maxLine); err != nil {
		_ = f.Close()
		return nil, err
	}
	return w, nil
}

// SourceOf returns the device and inode of a file, the generation-free part
// of its RecordSource. Both are zero where the platform has none.
func SourceOf(fi os.FileInfo) RecordSource {
	k := keyOf(fi)
	return RecordSource{Device: k.dev, Inode: k.ino}
}

// Each calls fn for every complete line of the window, oldest first. Memory
// stays at one line buffer whatever the window's size.
func (w *TailWindow) Each(fn func(Line) error) error {
	if w.f == nil || w.Boundary <= w.Start {
		return nil
	}
	lr := NewLineReader(io.NewSectionReader(w.f, w.Start, w.Boundary-w.Start), w.Start, 0)
	for {
		line, err := lr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := fn(line); err != nil {
			return err
		}
	}
}

// Tail returns the bytes just before the boundary, or nil.
func (w *TailWindow) Tail() []byte {
	if w.f == nil {
		return nil
	}
	return readTail(w.f, w.Boundary)
}

// Close closes the window's file.
func (w *TailWindow) Close() error {
	if w.f == nil {
		return nil
	}
	err := w.f.Close()
	w.f = nil
	return err
}

// LiveBoundary returns the offset just past the last "\n" among the first
// size bytes of f, or 0 when there is none.
func LiveBoundary(f io.ReaderAt, size int64) (int64, error) {
	buf := make([]byte, historyChunkBytes)
	for pos := size; pos > 0; {
		lo := max(pos-int64(len(buf)), 0)
		chunk := buf[:pos-lo]
		if err := readFull(f, chunk, lo); err != nil {
			return 0, err
		}
		if i := bytes.LastIndexByte(chunk, '\n'); i >= 0 {
			return lo + int64(i) + 1, nil
		}
		pos = lo
	}
	return 0, nil
}

// TailStart returns where the last n counted lines before end begin. end
// must follow a "\n" (LiveBoundary) or be 0. It reads backwards one chunk at
// a time and keeps no line bytes, so memory does not grow with the file or
// the lines. With fewer than n lines it returns 0.
func TailStart(f io.ReaderAt, end int64, n, maxLine int) (int64, error) {
	if n <= 0 || end <= 0 {
		return end, nil
	}
	if maxLine <= 0 {
		maxLine = MaxLineBytes()
	}
	counts := func(start, lineEnd int64) (bool, error) {
		l := lineEnd - start - 1 // without "\n"
		if l == int64(maxLine)+1 || l == 1 {
			// Over the limit unless it ends in "\r"; a lone "\r" is blank.
			var b [1]byte
			if err := readFull(f, b[:], lineEnd-2); err != nil {
				return false, err
			}
			return (b[0] == '\r') == (l != 1), nil
		}
		return l > 0 && l <= int64(maxLine), nil
	}
	buf := make([]byte, historyChunkBytes)
	cur := end // end of the line being looked at
	count := 0
	// end-1 is the last line's "\n"; the scan looks for the ones before it.
	pos := end - 1
	for pos > 0 {
		lo := max(pos-int64(len(buf)), 0)
		chunk := buf[:pos-lo]
		if err := readFull(f, chunk, lo); err != nil {
			return 0, err
		}
		for i := len(chunk) - 1; i >= 0; i-- {
			if chunk[i] != '\n' {
				continue
			}
			start := lo + int64(i) + 1
			ok, err := counts(start, cur)
			if err != nil {
				return 0, err
			}
			if ok {
				if count++; count == n {
					return start, nil
				}
			}
			cur = start
		}
		pos = lo
	}
	return 0, nil
}

// readFull reads len(p) bytes at off. A file that shrank meanwhile is an
// error: the caller's offsets no longer hold.
func readFull(f io.ReaderAt, p []byte, off int64) error {
	n, err := f.ReadAt(p, off)
	if n == len(p) {
		return nil
	}
	if err == nil || errors.Is(err, io.EOF) {
		err = io.ErrUnexpectedEOF
	}
	return err
}

// FollowedFiles lists the files a Follower with these paths reads now:
// each configured file, and the ".log" files of configured directories, up
// to maxFiles (DefaultMaxFollowedFiles when <= 0).
func FollowedFiles(paths []string, maxFiles int) []string {
	if maxFiles <= 0 {
		maxFiles = DefaultMaxFollowedFiles
	}
	var out []string
	seen := map[string]bool{}
	add := func(p string) {
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	for _, spec := range paths {
		if fi, err := os.Stat(spec); err == nil && fi.IsDir() {
			entries, _ := os.ReadDir(spec)
			for _, e := range entries {
				if e.Type().IsRegular() && strings.HasSuffix(e.Name(), ".log") {
					add(filepath.Join(spec, e.Name()))
				}
			}
			continue
		}
		add(spec)
	}
	if len(out) > maxFiles {
		out = out[:maxFiles]
	}
	return out
}

// ResumeAvailable reports whether a Follower can resume rp without a gap:
// the file rp names, or a copy of it, is still at its path or next to it
// after a rename, and holds at least rp.Offset bytes.
func ResumeAvailable(rp ResumePoint) bool {
	for _, p := range append([]string{rp.Source.Path}, siblings(rp.Source.Path)...) {
		if ok, _ := resumeFile(rp, p); ok {
			return true
		}
	}
	return false
}

// ResumeTail returns the bytes just before rp.Offset when the file rp names
// is still at its path, or nil.
func ResumeTail(rp ResumePoint) []byte {
	_, tail := resumeFile(rp, rp.Source.Path)
	return tail
}

// resumeFile reports whether the file at path goes on from rp, and the bytes
// before rp.Offset in it.
func resumeFile(rp ResumePoint, path string) (bool, []byte) {
	fi, err := os.Stat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() < rp.Offset {
		return false, nil
	}
	f, err := os.Open(path) // read-only
	if err != nil {
		return false, nil
	}
	defer func() { _ = f.Close() }()
	if fi, err = f.Stat(); err != nil || !rp.heldBy(f, fi) {
		return false, nil
	}
	return true, readTail(f, rp.Offset)
}
