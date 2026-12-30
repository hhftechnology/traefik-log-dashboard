package logs

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var errDisk = errors.New("synthetic disk error")

// brokenAt reads like data until an offset below limit is asked for.
type brokenAt struct {
	data  string
	limit int64
}

func (b brokenAt) ReadAt(p []byte, off int64) (int, error) {
	if off < b.limit {
		return 0, errDisk
	}
	return strings.NewReader(b.data).ReadAt(p, off)
}

func TestReadErrorsAreReported(t *testing.T) {
	text := strings.Repeat("line\n", 10)
	f := brokenAt{text, int64(len(text))}
	end := int64(len(text))
	if _, err := ScanBackward(f, end, 100, func([]byte, int64) bool { return true }); !errors.Is(err, errDisk) {
		t.Errorf("ScanBackward: %v", err)
	}
	if _, err := LiveBoundary(f, end); !errors.Is(err, errDisk) {
		t.Errorf("LiveBoundary: %v", err)
	}
	if _, err := TailStart(f, end, 3, 100); !errors.Is(err, errDisk) {
		t.Errorf("TailStart: %v", err)
	}
	// A file that got shorter while it was read.
	if err := readFull(strings.NewReader("ab"), make([]byte, 5), 0); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("readFull: %v", err)
	}
}

// ScanBackward stops at the record its reader refuses and says where to go
// on; a second scan from there sees the rest.
func TestScanBackwardResumes(t *testing.T) {
	text := "one\ntwo\r\n\nthree\n"
	var got []string
	visit := func(limit int) func([]byte, int64) bool {
		return func(line []byte, _ int64) bool {
			if len(got) == limit {
				return false
			}
			got = append(got, string(line))
			return true
		}
	}
	at := int64(len(text))
	for limit := 1; limit <= 3; limit++ {
		next, err := ScanBackward(strings.NewReader(text), at, 0, visit(limit))
		if err != nil {
			t.Fatal(err)
		}
		at = next
	}
	if strings.Join(got, ",") != "three,two,one" || at != 0 {
		t.Errorf("read %v, ended at %d", got, at)
	}
}

func TestPlanTailRefusals(t *testing.T) {
	dir := t.TempDir()
	if _, err := PlanTail(filepath.Join(dir, "none"), 5, 100); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing file: %v", err)
	}
	if _, err := PlanTail(dir, 5, 100); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("a directory: %v", err)
	}
	p := filepath.Join(dir, "a.log")
	if err := os.WriteFile(p, []byte("one\ntwo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w, err := PlanTail(p, 5, 100)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Each(func(Line) error { return errDisk }); !errors.Is(err, errDisk) {
		t.Errorf("the reader's error became %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Errorf("a second close: %v", err)
	}
}

// Reading in batches returns every record once, whatever the limits.
func TestStreamInBatches(t *testing.T) {
	p := filepath.Join(t.TempDir(), "access.log")
	if err := os.WriteFile(p, []byte(strings.Join(testLogLines, "\n\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, lim := range map[string][2]int{"defaults": {0, 0}, "one line": {1, 0}, "few bytes": {10, 1}} {
		t.Run(name, func(t *testing.T) {
			var pos int64
			var got int
			for range 10 {
				recs, next, err := StreamFromPosition(t.Context(), p, pos, lim[0], lim[1])
				if err != nil {
					t.Fatal(err)
				}
				got += len(recs)
				if len(recs) == 0 {
					break
				}
				pos = next
			}
			if got != len(testLogLines) {
				t.Errorf("read %d records, want %d", got, len(testLogLines))
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := StreamFromPosition(ctx, p, 0, 0, 0); !errors.Is(err, context.Canceled) {
		t.Errorf("a cancelled read: %v", err)
	}
	if _, _, err := StreamFromPosition(t.Context(), p+".none", 0, 0, 0); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing file: %v", err)
	}
}

// The follower hands back the error of the function it feeds.
func TestFollowerStopsOnReaderError(t *testing.T) {
	p := filepath.Join(t.TempDir(), "access.log")
	appendTo(t, p, seqLines(1, 5))
	fl, _ := newTestFollower(t, FollowOptions{Paths: []string{p}})
	if err := fl.poll(t.Context(), func(FollowBatch) error { return errDisk }); !errors.Is(err, errDisk) {
		t.Errorf("got %v", err)
	}
}
