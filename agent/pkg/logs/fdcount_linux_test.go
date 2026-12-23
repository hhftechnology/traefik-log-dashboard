//go:build linux

package logs

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func openDescriptors(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	return len(entries)
}

// TestFollowDescriptorBound rotates a followed file 1,000 times, by rename,
// copy-truncate and removal, and checks after every poll that the follower
// holds at most two descriptors for it: the file and, while draining, the
// rotated one (#6).
func TestFollowDescriptorBound(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "access.log")
	appendTo(t, p, seqLines(1, 1))
	base := openDescriptors(t)
	fl, clk := newTestFollower(t, FollowOptions{Paths: []string{p}})
	c := newCollector()
	mustPoll(t, fl, c)

	const rotations = 1000
	seq, peak := 1, 0
	check := func(i int) {
		if n := openDescriptors(t) - base; n > 2 {
			t.Fatalf("rotation %d: %d descriptors above the start, want at most 2", i, n)
		} else if n > peak {
			peak = n
		}
	}
	for i := 1; i <= rotations; i++ {
		switch i % 3 {
		case 0: // rename, then the new file
			_ = os.Remove(p + ".1")
			if err := os.Rename(p, p+".1"); err != nil {
				t.Fatal(err)
			}
			seq++
			appendTo(t, p, seqLines(seq, seq))
		case 1: // copy-truncate
			copyTruncate(t, p)
			seq++
			appendTo(t, p, seqLines(seq, seq))
		case 2: // removed, drained, recreated after the drain time
			if err := os.Remove(p); err != nil {
				t.Fatal(err)
			}
			mustPoll(t, fl, c)
			check(i)
			clk.advance(DefaultDrainTimeout)
			mustPoll(t, fl, c)
			if n := openDescriptors(t) - base; n != 0 {
				t.Fatalf("rotation %d: %d descriptors held for a removed file", i, n)
			}
			seq++
			appendTo(t, p, seqLines(seq, seq))
		}
		mustPoll(t, fl, c)
		check(i)
	}
	fl.Close()
	if n := openDescriptors(t) - base; n != 0 {
		t.Fatalf("%d descriptors left after Close", n)
	}
	c.expect(t, p, 1, seq)
	t.Logf("descriptors: %d rotations, peak %d above the start, 0 after Close", rotations, peak)
}

// TestFollowDrainTiming measures how long a rotated file stays open when
// the writer keeps it and the new file stays empty: the drain timeout.
func TestFollowDrainTiming(t *testing.T) {
	p := filepath.Join(t.TempDir(), "access.log")
	appendTo(t, p, seqLines(1, 1))
	const drain = 200 * time.Millisecond
	fl := NewFollower(FollowOptions{Paths: []string{p}, DrainTimeout: drain})
	t.Cleanup(fl.Close)
	c := newCollector()
	mustPoll(t, fl, c)
	if err := os.Rename(p, p+".1"); err != nil {
		t.Fatal(err)
	}
	appendTo(t, p, "")
	start := time.Now()
	mustPoll(t, fl, c)
	for fl.Status().Sources[0].State == FollowStateDraining {
		time.Sleep(5 * time.Millisecond)
		mustPoll(t, fl, c)
	}
	took := time.Since(start)
	if took < drain || took > drain+500*time.Millisecond {
		t.Fatalf("drained after %s, want about %s", took, drain)
	}
	t.Logf("drain: rotated file closed %s after the rename with a %s timeout", took.Round(time.Millisecond), drain)
}
