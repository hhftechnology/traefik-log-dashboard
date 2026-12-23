package logs

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// bruteTailStart finds the start of the last n counted lines by reading
// forward with the line reader.
func bruteTailStart(data []byte, end int64, n, maxLine int) int64 {
	lr := NewLineReader(bytes.NewReader(data[:end]), 0, maxLine)
	var starts []int64
	for {
		l, err := lr.Next()
		if err != nil {
			break
		}
		if l.Text != "" {
			starts = append(starts, l.Offset)
		}
	}
	if n <= 0 {
		return end
	}
	if len(starts) < n {
		return 0
	}
	return starts[len(starts)-n]
}

func TestTailStartMatchesForwardRead(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	const maxLine = 40
	for round := range 200 {
		var b bytes.Buffer
		lines := rng.IntN(60)
		for range lines {
			switch rng.IntN(8) {
			case 0:
				b.WriteString("\n") // blank
			case 1:
				b.WriteString("\r\n") // blank with CR
			case 2:
				b.WriteString(strings.Repeat("y", maxLine) + "\r\n") // fits only with CR trimmed
			case 3:
				b.WriteString(strings.Repeat("z", maxLine+1) + "\n") // too long
			case 4:
				b.WriteString(strings.Repeat("w", 70_000+rng.IntN(70_000)) + "\n") // spans chunks
			default:
				b.WriteString(strings.Repeat("a", 1+rng.IntN(maxLine)) + "\n")
			}
		}
		if rng.IntN(2) == 0 {
			b.WriteString("partial") // a line still being written
		}
		data := b.Bytes()
		r := bytes.NewReader(data)
		end, err := LiveBoundary(r, int64(len(data)))
		if err != nil {
			t.Fatal(err)
		}
		if want := int64(bytes.LastIndexByte(data, '\n') + 1); end != want {
			t.Fatalf("round %d: boundary %d, want %d", round, end, want)
		}
		for _, n := range []int{0, 1, 2, 5, lines, lines + 3} {
			got, err := TailStart(r, end, n, maxLine)
			if err != nil {
				t.Fatal(err)
			}
			if want := bruteTailStart(data, end, n, maxLine); got != want {
				t.Fatalf("round %d n=%d: start %d, want %d", round, n, got, want)
			}
		}
	}
}

func writeLines(t *testing.T, path string, from, to int) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	for i := from; i <= to; i++ {
		if _, err := fmt.Fprintf(f, "line-%06d\n", i); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPlanTailWindow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "access.log")
	writeLines(t, path, 1, 100)
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	_, _ = f.WriteString("line-000101-incomp")
	_ = f.Close()

	for _, tc := range []struct{ n, want int }{{0, 0}, {10, 10}, {100, 100}, {5000, 100}} {
		w, err := PlanTail(path, tc.n, 0)
		if err != nil {
			t.Fatal(err)
		}
		if w.Source.Generation != 1 || w.Source.Path != path || w.Boundary != 100*12 {
			t.Fatalf("n=%d: window %+v", tc.n, w)
		}
		var got []string
		if err := w.Each(func(l Line) error { got = append(got, l.Text); return nil }); err != nil {
			t.Fatal(err)
		}
		_ = w.Close()
		if len(got) != tc.want {
			t.Fatalf("n=%d: %d lines, want %d", tc.n, len(got), tc.want)
		}
		if tc.want > 0 && got[len(got)-1] != "line-000100" {
			t.Fatalf("n=%d: last line %q", tc.n, got[len(got)-1])
		}
	}
}

func TestTailEmptyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "access.log")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	w, err := PlanTail(path, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()
	if w.Start != 0 || w.Boundary != 0 {
		t.Fatalf("window %+v", w)
	}
	calls := 0
	_ = w.Each(func(Line) error { calls++; return nil })
	if calls != 0 {
		t.Fatalf("%d lines from an empty file", calls)
	}
}

// TestTailBoundedMemory reads the tail of a 500 MB sparse file: the bytes
// allocated stay near one chunk and one line buffer, not the file's size,
// both when the tail is found at the end and when the scan crosses the whole
// file because it holds fewer lines than asked for.
func TestTailBoundedMemory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "big.log")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	const hole = 500 << 20
	if err := f.Truncate(hole); err != nil {
		t.Skipf("sparse file not supported: %v", err)
	}
	var b bytes.Buffer
	b.WriteString("\n")
	for i := range 6000 {
		fmt.Fprintf(&b, `{"RequestPath":"/item/%06d","DownstreamStatus":200}`+"\n", i)
	}
	if _, err := f.WriteAt(b.Bytes(), hole); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	for _, n := range []int{5000, 10000} {
		runtime.GC()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		w, err := PlanTail(path, n, 0)
		if err != nil {
			t.Fatal(err)
		}
		lines, bytesSeen := 0, 0
		if err := w.Each(func(l Line) error { lines++; bytesSeen += len(l.Text); return nil }); err != nil {
			t.Fatal(err)
		}
		_ = w.Close()
		runtime.ReadMemStats(&after)
		alloc := after.TotalAlloc - before.TotalAlloc
		// Two chunk buffers, one line buffer and the line strings handed to
		// the callback (about 50 bytes each).
		bound := uint64(2*historyChunkBytes + MaxLineBytes() + 2 + 4096 + bytesSeen*2 + 1<<20)
		t.Logf("n=%d: %d lines, %d bytes allocated (bound %d) for a %d MB file", n, lines, alloc, bound, (hole+b.Len())>>20)
		if want := min(n, 6000); lines != want {
			t.Fatalf("n=%d: %d lines, want %d", n, lines, want)
		}
		if alloc > bound {
			t.Fatalf("n=%d: allocated %d bytes, bound %d", n, alloc, bound)
		}
	}
}

func TestResumeAvailable(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "access.log")
	writeLines(t, path, 1, 10)
	w, err := PlanTail(path, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	rp := ResumePoint{Source: w.Source, Offset: w.Boundary}
	if !ResumeAvailable(rp) {
		t.Fatal("current file not available")
	}
	if ResumeAvailable(ResumePoint{Source: w.Source, Offset: w.Boundary + 1}) {
		t.Fatal("offset past the end counted as available")
	}
	if err := os.Rename(path, path+".1"); err != nil {
		t.Fatal(err)
	}
	writeLines(t, path, 1, 3)
	if !ResumeAvailable(rp) {
		t.Fatal("renamed file not found next to its path")
	}
	if err := os.Remove(path + ".1"); err != nil {
		t.Fatal(err)
	}
	if ResumeAvailable(rp) {
		t.Fatal("removed file counted as available")
	}
}

func TestFollowedFiles(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"b.log", "a.log", "c.txt"} {
		if err := os.WriteFile(filepath.Join(dir, n), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	other := filepath.Join(t.TempDir(), "x.log")
	got := FollowedFiles([]string{dir, other, other}, 0)
	want := []string{filepath.Join(dir, "a.log"), filepath.Join(dir, "b.log"), other}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if got := FollowedFiles([]string{dir, other}, 1); len(got) != 1 {
		t.Fatalf("max files not applied: %v", got)
	}
}
