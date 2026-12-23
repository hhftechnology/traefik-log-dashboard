package archive_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/archive"
	archivesink "github.com/hhftechnology/traefik-log-dashboard/server/internal/archive/sink"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

func cleaner(h *harness) *archive.Cleaner {
	return &archive.Cleaner{Svc: h.svc, BatchRows: 100, Pause: time.Millisecond}
}

// TestArchiveAgeExpiry: a cleanup deletes the records older than the age
// budget, of every agent, and keeps the counts right; records that arrive
// already older than it are not archived at all.
func TestArchiveAgeExpiry(t *testing.T) {
	eachEngine(t, func(t *testing.T, s store.Store, _ func(t *testing.T) string) {
		h := newHarness(t, s)
		h.on(func(set *archive.Settings) { set.MaxAge = 2 * time.Hour })
		h.commit(t, "a1", records(t0.Add(-90*time.Minute), 300, 0))
		h.commit(t, "a2", records(t0.Add(-30*time.Minute), 300, 0))
		h.commit(t, "a1", records(t0.Add(-3*time.Hour), 5, 0)) // past the budget on arrival
		if u := usage(t, s, "a1", "a2"); u.Records != 600 {
			t.Fatalf("archived %d, want 600", u.Records)
		}
		h.clock.Add(time.Hour) // a1's records are now 2.5 h to 2.5 h - 300 s old
		rep, err := cleaner(h).Cycle(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if rep.Expired != 300 || rep.Trimmed != 0 {
			t.Fatalf("report = %+v, want 300 expired", rep)
		}
		u := usage(t, s, "a1", "a2")
		if u.Records != 300 || len(all(t, s, "a1")) != 0 || len(all(t, s, "a2")) != 300 {
			t.Fatalf("after expiry %+v", u)
		}
		if summaryRequests(t, s, "a1") != 305 {
			t.Fatal("expiry changed the summaries")
		}
	})
}

// TestArchiveBudgetExpiry: past the byte budget a cleanup deletes the
// oldest records, of any agent, until the archive is at LowWater of it,
// and the summaries keep every count.
func TestArchiveBudgetExpiry(t *testing.T) {
	eachEngine(t, func(t *testing.T, s store.Store, _ func(t *testing.T) string) {
		h := newHarness(t, s)
		h.on(func(set *archive.Settings) { set.MaxBytes = 1 << 30 })
		h.commit(t, "a1", records(t0.Add(-time.Hour), 400, 0))
		h.commit(t, "a2", records(t0, 400, 0))
		u := usage(t, s, "a1", "a2")
		// Shrink the budget under what is held.
		budget := u.Bytes / 2
		h.on(func(set *archive.Settings) { set.MaxBytes = budget })
		if _, err := cleaner(h).Cycle(context.Background()); err != nil {
			t.Fatal(err)
		}
		after := usage(t, s, "a1", "a2")
		if after.Bytes > int64(float64(budget)*archive.LowWater) || after.Bytes < int64(float64(budget)*archive.LowWater)-200*200 {
			t.Fatalf("after trim %d bytes, budget %d", after.Bytes, budget)
		}
		// The oldest went first: all of a1's are older than a2's.
		if len(all(t, s, "a1")) != 0 || after.Oldest.Before(t0.Add(-400*time.Second)) {
			t.Fatalf("trim did not take the oldest first: a1 keeps %d, oldest %s", len(all(t, s, "a1")), after.Oldest)
		}
		if summaryRequests(t, s, "a1") != 400 || summaryRequests(t, s, "a2") != 400 {
			t.Fatal("trimming changed the summaries")
		}
	})
}

// TestQuotaExhaustionAnalyticsContinue: at the byte budget new records
// are dropped and counted, the status says full, the summaries count every
// record, and the archive reports the range that stays searchable; a
// cleanup then makes room and archiving goes on.
func TestQuotaExhaustionAnalyticsContinue(t *testing.T) {
	eachEngine(t, func(t *testing.T, s store.Store, _ func(t *testing.T) string) {
		h := newHarness(t, s)
		h.on(nil)
		h.commit(t, "a1", records(t0, 100, 0))
		held := usage(t, s, "a1").Bytes
		h.on(func(set *archive.Settings) { set.MaxBytes = held + 50*int64(archive.Size(all(t, s, "a1")[0])) })
		h.commit(t, "a1", records(t0.Add(time.Minute), 100, 100)) // about 50 fit
		h.commit(t, "a1", records(t0.Add(2*time.Minute), 100, 200))
		ctx := context.Background()
		st, err := h.svc.State(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if st.Status != archive.StatusFull || st.Dropped < 100 || st.Records+st.Dropped != 300 {
			t.Fatalf("state = %+v, want full with every record archived or dropped", st)
		}
		if n := summaryRequests(t, s, "a1"); n != 300 {
			t.Fatalf("summaries count %d, want 300", n)
		}
		oldest, newest, ok, err := h.svc.Range(ctx, "a1")
		if err != nil || !ok || !oldest.Equal(t0.Add(-99*time.Second)) || !newest.Before(t0.Add(2*time.Minute)) {
			t.Fatalf("searchable range %s to %s %v %v", oldest, newest, ok, err)
		}
		if _, err := cleaner(h).Cycle(ctx); err != nil {
			t.Fatal(err)
		}
		if st := h.svc.Status(); st != archive.StatusRecording {
			t.Fatalf("after cleanup status = %s", st)
		}
		before := usage(t, s, "a1").Records
		h.commit(t, "a1", records(t0.Add(3*time.Minute), 10, 300))
		if usage(t, s, "a1").Records != before+10 {
			t.Fatal("archiving did not go on after cleanup")
		}
	})
}

// failingArchive makes every insert fail after writing, as a full disk
// does part way through.
type failingArchive struct{ store.Archive }

func (f failingArchive) InsertTx(ctx context.Context, tx store.Tx, recs []store.ArchiveRecord) error {
	if err := f.Archive.InsertTx(ctx, tx, recs[:1]); err != nil {
		return err
	}
	return errors.New("disk full")
}

// TestDiskFullArchiveStops: when free space falls to the reserve kept for
// the dashboard's state, the archive stops writing, drops and counts what
// arrives, readiness reports it, and the summaries go on; a write that
// fails part way is rolled back alone and the batch commits.
func TestDiskFullArchiveStops(t *testing.T) {
	eachEngine(t, func(t *testing.T, s store.Store, _ func(t *testing.T) string) {
		h := newHarness(t, s)
		h.on(nil)
		const total = 10 << 30
		free := uint64(5 << 30)
		h.svc.Disk = func() (uint64, uint64, bool) { return free, total, true }
		h.commit(t, "a1", records(t0, 10, 0))
		if h.svc.Pressure() != nil || len(all(t, s, "a1")) != 10 {
			t.Fatalf("plenty of space: pressure %v", h.svc.Pressure())
		}
		// The reserve is 1 GiB (a tenth of 10 GiB); reading the disk is
		// cached for a second.
		free = archive.Reserve(total) * 12 / 10
		time.Sleep(1100 * time.Millisecond)
		if err := h.svc.Pressure(); err == nil || !strings.Contains(err.Error(), "close to the reserve") {
			t.Fatalf("near the reserve: pressure %v", err)
		}
		free = archive.Reserve(total) - 1
		time.Sleep(1100 * time.Millisecond)
		h.commit(t, "a1", records(t0.Add(time.Minute), 10, 10))
		if len(all(t, s, "a1")) != 10 || h.svc.Status() != archive.StatusLowDisk || h.svc.Pressure() == nil {
			t.Fatalf("at the reserve: %d archived, status %s", len(all(t, s, "a1")), h.svc.Status())
		}
		if n := summaryRequests(t, s, "a1"); n != 20 {
			t.Fatalf("summaries count %d, want 20", n)
		}
		// A write that fails part way.
		free = 5 << 30
		time.Sleep(1100 * time.Millisecond)
		h.svc.Store = failingArchive{s.Archive()}
		h.sinks[1] = &archivesink.Sink{Svc: h.svc}
		h.commit(t, "a1", records(t0.Add(2*time.Minute), 10, 20))
		h.svc.Store = s.Archive()
		if len(all(t, s, "a1")) != 10 || summaryRequests(t, s, "a1") != 30 {
			t.Fatalf("failed write: %d archived, %d summarized", len(all(t, s, "a1")), summaryRequests(t, s, "a1"))
		}
		if st := h.svc.Status(); st != archive.StatusFailing {
			t.Fatalf("status after a failed write = %s", st)
		}
		usage(t, s, "a1")
		st, _ := h.svc.State(context.Background())
		if st.Dropped != 20 {
			t.Fatalf("dropped %d, want 20", st.Dropped)
		}
	})
}

// TestCleanupInterruptedResumes: a cleanup cut off after its first batch
// leaves the counts matching the rows, and the next one finishes.
func TestCleanupInterruptedResumes(t *testing.T) {
	eachEngine(t, func(t *testing.T, s store.Store, _ func(t *testing.T) string) {
		h := newHarness(t, s)
		h.on(func(set *archive.Settings) { set.MaxAge = time.Hour })
		h.commit(t, "a1", records(t0, 450, 0))
		h.commit(t, "a2", records(t0, 450, 0))
		h.clock.Add(3 * time.Hour)
		ctx, cancel := context.WithCancel(context.Background())
		c := cleaner(h)
		c.AfterBatch = func(string, int) { cancel() }
		if _, err := c.Cycle(ctx); !errors.Is(err, context.Canceled) {
			t.Fatalf("cut-off cycle = %v", err)
		}
		u := usage(t, s, "a1", "a2")
		if u.Records != 800 {
			t.Fatalf("after one batch %d records, want 800", u.Records)
		}
		c.AfterBatch = nil
		rep, err := c.Cycle(context.Background())
		if err != nil || rep.Expired != 800 {
			t.Fatalf("resumed cycle = %+v %v", rep, err)
		}
		if u := usage(t, s, "a1", "a2"); u.Records != 0 || u.Bytes != 0 {
			t.Fatalf("after resume %+v", u)
		}
	})
}

// TestArchiveDisableStopsWrites: turning the archive off stops new records
// at once and keeps the stored ones; a purge deletes what was archived
// before it, survives a restart and keeps what came after.
func TestArchiveDisableStopsWrites(t *testing.T) {
	eachEngine(t, func(t *testing.T, s store.Store, _ func(t *testing.T) string) {
		ctx := context.Background()
		h := newHarness(t, s)
		on, off := true, false
		if _, err := h.svc.Update(ctx, archive.Patch{Enabled: &on}); err != nil {
			t.Fatal(err)
		}
		h.commit(t, "a1", records(t0, 20, 0))
		if _, err := h.svc.Update(ctx, archive.Patch{Enabled: &off}); err != nil {
			t.Fatal(err)
		}
		h.commit(t, "a1", records(t0.Add(time.Minute), 20, 20))
		if n := len(all(t, s, "a1")); n != 20 || summaryRequests(t, s, "a1") != 40 {
			t.Fatalf("after disabling: %d archived", n)
		}
		// Purge, then archive more before the cleaner runs.
		if err := h.svc.Purge(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := h.svc.Update(ctx, archive.Patch{Enabled: &on}); err != nil {
			t.Fatal(err)
		}
		h.commit(t, "a1", records(t0.Add(2*time.Minute), 5, 40))
		// A restart before the purge ran: it resumes from the stored marker.
		h2 := newHarness(t, s)
		if st, _ := h2.svc.State(ctx); !st.Purging || !h2.svc.Current().Enabled {
			t.Fatalf("after restart: purging %v, enabled %v", st.Purging, h2.svc.Current().Enabled)
		}
		h2.clock.Add(2 * time.Minute)
		rep, err := cleaner(h2).Cycle(ctx)
		if err != nil || rep.Purged != 20 {
			t.Fatalf("purge cycle = %+v %v", rep, err)
		}
		if n := len(all(t, s, "a1")); n != 5 {
			t.Fatalf("after purge %d records, want the 5 archived after it", n)
		}
		if st, _ := h2.svc.State(ctx); st.Purging {
			t.Fatal("purge still pending")
		}
	})
}

// TestOldestAvailableShown: the archive reports the oldest and newest
// records it can search, over every agent and per agent, and the range
// moves forward as records expire.
func TestOldestAvailableShown(t *testing.T) {
	eachEngine(t, func(t *testing.T, s store.Store, _ func(t *testing.T) string) {
		ctx := context.Background()
		h := newHarness(t, s)
		st, err := h.svc.State(ctx)
		if err != nil || !st.Oldest.IsZero() || !st.Newest.IsZero() {
			t.Fatalf("empty archive range %s to %s %v", st.Oldest, st.Newest, err)
		}
		h.on(func(set *archive.Settings) { set.MaxAge = time.Hour })
		h.commit(t, "a1", records(t0.Add(-50*time.Minute), 10, 0))
		h.commit(t, "a2", records(t0, 10, 0))
		st, _ = h.svc.State(ctx)
		if !st.Oldest.Equal(t0.Add(-50*time.Minute-9*time.Second)) || !st.Newest.Equal(t0) {
			t.Fatalf("range %s to %s", st.Oldest, st.Newest)
		}
		h.clock.Add(20 * time.Minute)
		if _, err := cleaner(h).Cycle(ctx); err != nil {
			t.Fatal(err)
		}
		st, _ = h.svc.State(ctx)
		if !st.Oldest.Equal(t0.Add(-9 * time.Second)) {
			t.Fatalf("after expiry oldest %s", st.Oldest)
		}
		if _, _, ok, _ := h.svc.Range(ctx, "a1"); ok {
			t.Fatal("a1 still has a range after its records expired")
		}
	})
}
