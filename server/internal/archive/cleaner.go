package archive

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// Cleanup defaults. Batches are the size T12.3 measured for summary
// pruning: short enough that an ingest batch waits at most about 100 ms
// for the SQLite writer.
const (
	CleanBatchRows = 500
	CleanPause     = 50 * time.Millisecond
	CleanEvery     = time.Minute
	// CleanSettle is how long the cleaner waits after a wake, so a burst
	// of full batches leads to one cleanup.
	CleanSettle = time.Second
	// LowWater is the share of the byte budget a size cleanup brings the
	// archive down to, so it does not run for every batch.
	LowWater = 0.9
)

// Cleaner expires records by age and by size, whichever limit is reached
// first, and carries out purges. Each batch deletes the oldest records and
// updates the counts in one short transaction, so a cleanup that is cut
// off (shutdown, kill, store outage) leaves the counts right and the next
// one simply goes on. It runs whether or not the archive is recording, so
// records of a disabled archive still expire.
type Cleaner struct {
	Svc *Service
	// BatchRows, Pause, Every and Settle default to the constants above.
	BatchRows int
	Pause     time.Duration
	Every     time.Duration
	Settle    time.Duration
	// AfterBatch, when set, is called after every batch (tests).
	AfterBatch func(kind string, deleted int)
}

// Report says what a cycle deleted.
type Report struct {
	Purged, Expired, Trimmed int
}

func orDefault[T int | time.Duration](v, def T) T {
	if v <= 0 {
		return def
	}
	return v
}

// Run cleans every Every, and soon after a wake, until ctx ends.
func (c *Cleaner) Run(ctx context.Context) {
	every, settle := orDefault(c.Every, CleanEvery), orDefault(c.Settle, CleanSettle)
	timer := time.NewTimer(settle)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.Svc.wake:
			timer.Reset(settle)
			continue
		case <-timer.C:
		}
		rep, err := c.Cycle(ctx)
		switch {
		case err != nil && ctx.Err() == nil:
			c.Svc.log().Warn("archive cleanup stopped; the next one goes on", "err", err.Error())
		case rep.Purged+rep.Expired+rep.Trimmed > 0:
			c.Svc.log().Info("archive cleaned", "purged", rep.Purged, "expired", rep.Expired, "trimmed", rep.Trimmed)
		}
		timer.Reset(every)
	}
}

// Cycle runs one cleanup: an unfinished purge, then expiry by age, then
// by size down to LowWater of the budget. It ends by reading the store's
// byte count, which the sink then counts on from.
func (c *Cleaner) Cycle(ctx context.Context) (Report, error) {
	var rep Report
	svc := c.Svc
	set := svc.Current()
	if through := svc.purge.Load(); through > 0 {
		n, err := c.drain(ctx, "purge", func(limit int) (int, error) {
			n, _, err := svc.Store.DeleteBatch(ctx, storeDelete(time.Time{}, through), limit)
			return n, err
		})
		rep.Purged = n
		if err != nil {
			return rep, fmt.Errorf("purging: %w", err)
		}
		if err := svc.finishPurge(ctx, through); err != nil {
			return rep, fmt.Errorf("purging: %w", err)
		}
	}
	before := svc.now().Add(-set.MaxAge)
	n, err := c.drain(ctx, "age", func(limit int) (int, error) {
		n, _, err := svc.Store.DeleteBatch(ctx, storeDelete(before, 0), limit)
		return n, err
	})
	rep.Expired = n
	if err != nil {
		return rep, fmt.Errorf("expiring by age: %w", err)
	}
	u, err := svc.Store.Usage(ctx)
	if err != nil {
		return rep, err
	}
	if u.Bytes >= set.MaxBytes || svc.full.Load() {
		// Full, or records were dropped for lack of room: make some.
		n, err := c.trim(ctx, u.Bytes, int64(float64(set.MaxBytes)*LowWater))
		rep.Trimmed = n
		if err != nil {
			return rep, fmt.Errorf("expiring by size: %w", err)
		}
		if u, err = svc.Store.Usage(ctx); err != nil {
			return rep, err
		}
	}
	svc.used.Store(u.Bytes)
	if float64(u.Bytes) <= float64(set.MaxBytes)*LowWater {
		svc.full.Store(false)
	}
	return rep, nil
}

// drain runs batch until one deletes fewer than the batch size, pausing
// between full batches so ingestion gets the writer.
func (c *Cleaner) drain(ctx context.Context, kind string, batch func(limit int) (int, error)) (int, error) {
	limit, pause := orDefault(c.BatchRows, CleanBatchRows), orDefault(c.Pause, CleanPause)
	total := 0
	for {
		n, err := batch(limit)
		total += max(n, 0)
		if c.AfterBatch != nil {
			c.AfterBatch(kind, n)
		}
		if err != nil {
			return total, err
		}
		if err := ctx.Err(); err != nil {
			return total, err
		}
		if n < limit {
			return total, nil
		}
		select {
		case <-ctx.Done():
			return total, ctx.Err()
		case <-time.After(pause):
		}
	}
}

// trim deletes the oldest records until used is at most target.
func (c *Cleaner) trim(ctx context.Context, used, target int64) (int, error) {
	limit, pause := orDefault(c.BatchRows, CleanBatchRows), orDefault(c.Pause, CleanPause)
	total := 0
	for used > target {
		n, b, err := c.Svc.Store.DeleteBatch(ctx, storeDelete(time.Time{}, 0), limit)
		total += n
		used -= b
		if c.AfterBatch != nil {
			c.AfterBatch("size", n)
		}
		if err != nil {
			return total, err
		}
		if n < limit || used <= target {
			return total, nil
		}
		select {
		case <-ctx.Done():
			return total, ctx.Err()
		case <-time.After(pause):
		}
	}
	return total, nil
}

func storeDelete(before time.Time, throughID int64) store.ArchiveDelete {
	return store.ArchiveDelete{Before: before, ThroughID: throughID}
}

// finishPurge clears a purge that has deleted everything up to through,
// unless a newer purge replaced it meanwhile.
func (s *Service) finishPurge(ctx context.Context, through int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.purge.Load() != through {
		return nil
	}
	if err := s.Settings.Store.Delete(ctx, PurgeKey); err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	s.purge.Store(0)
	return nil
}
