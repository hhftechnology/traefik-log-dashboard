// Package sink archives ingest batches into the opt-in raw archive. It is
// apart from package archive so the API can use the archive without
// importing ingestion.
package sink

import (
	"context"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/archive"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/ingest"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// Sink archives each ingest batch's records in the batch's transaction,
// after the summaries, so a record is archived exactly once and replayed
// records are never archived twice. It never fails a batch: when the
// archive is off nothing is written, when it is full or short of disk the
// batch's records are counted as dropped, and when its write fails that
// write alone is rolled back (to a savepoint) and the summaries commit.
type Sink struct {
	Svc *archive.Service
}

// Name names the sink in ingest errors.
func (s *Sink) Name() string { return "archive" }

// savepoint scopes the archive's writes inside the batch transaction.
const savepoint = "archive_records"

// Apply archives the batch's records.
func (s *Sink) Apply(ctx context.Context, tx store.Tx, b *ingest.Batch) error {
	svc := s.Svc
	set := svc.Current()
	if !set.Enabled || len(b.Records) == 0 {
		return nil
	}
	now := svc.Clock()
	oldest := now.Add(-set.MaxAge)
	recs := make([]store.ArchiveRecord, 0, len(b.Records))
	var bytes int64
	for _, in := range b.Records {
		r, ok := archive.Redact(b.AgentID, in.Record, set, now)
		if !ok || r.Time.Before(oldest) {
			// Unreadable records are counted by the summaries; records
			// already past the age budget would be expired at once.
			continue
		}
		recs = append(recs, r)
		bytes += r.Bytes
	}
	if len(recs) == 0 {
		return nil
	}
	if svc.Admission(set) != archive.StatusRecording {
		svc.Dropped(len(recs))
		return nil
	}
	if room := set.MaxBytes - svc.Used(); bytes > room {
		// Keep what fits; the cleaner makes room for the next batch.
		n, fit := 0, int64(0)
		for n < len(recs) && fit+recs[n].Bytes <= room {
			fit += recs[n].Bytes
			n++
		}
		svc.Full(len(recs) - n)
		recs, bytes = recs[:n], fit
		if n == 0 {
			return nil
		}
	}
	if _, err := tx.Exec(ctx, "SAVEPOINT "+savepoint); err != nil {
		return err
	}
	if err := svc.Store.InsertTx(ctx, tx, recs); err != nil {
		if _, rerr := tx.Exec(ctx, "ROLLBACK TO SAVEPOINT "+savepoint); rerr != nil {
			// The transaction can't go on; the batch is retried whole.
			return rerr
		}
		svc.Failed(len(recs))
		svc.Log().WarnContext(ctx, "archive write failed; the records were not archived and analytics go on",
			"agent", b.AgentID, "records", len(recs), "err", err.Error())
		_, err = tx.Exec(ctx, "RELEASE SAVEPOINT "+savepoint)
		return err
	}
	if _, err := tx.Exec(ctx, "RELEASE SAVEPOINT "+savepoint); err != nil {
		return err
	}
	// A transaction that is then rolled back and retried counts its bytes
	// twice here until the next cleanup reads the store's count again;
	// that can only make the archive stop a little early.
	svc.Added(bytes)
	return nil
}
