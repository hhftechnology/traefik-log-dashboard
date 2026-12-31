package store

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"
)

// Audit outcomes.
const (
	AuditSuccess = "success"
	AuditFailure = "failure"
)

// MaxAuditDetails bounds the details of one audit event, in bytes.
const MaxAuditDetails = 16 << 10

// AuditEvent is one entry of the audit log: who did what, to what, when
// and with what outcome. It never holds a secret; Details is a JSON
// object of typed fields that package audit builds and checks.
type AuditEvent struct {
	ID         string
	At         time.Time
	ActorKind  string
	ActorID    string
	Action     string
	TargetKind string
	TargetID   string
	Outcome    string
	RequestID  string
	IPPrefix   string
	Details    []byte
}

// AuditPosition is a place in the audit log, newest first: the events
// strictly older than it follow.
type AuditPosition struct {
	At time.Time
	ID string
}

// AuditQuery filters Audit.List. Empty fields do not filter. From is
// inclusive and To exclusive. Limit zero means 100.
type AuditQuery struct {
	ActorID    string
	Action     string
	TargetKind string
	TargetID   string
	From, To   *time.Time
	Before     *AuditPosition
	Limit      int
}

// MaxAuditPage bounds one page of Audit.List.
const MaxAuditPage = 1000

// Audit is the append-only audit log. Nothing changes or removes one
// event: entries leave only by age, through PruneOlderThan.
//
// Most events are not appended directly. A caller puts them in the context
// of the write they describe with WithAudit, and the engine inserts them
// in that write's transaction: if they can't be written, the write fails
// too.
type Audit interface {
	// Append writes one event in its own transaction, for events that
	// describe no write, such as a refused sign-in.
	Append(ctx context.Context, e AuditEvent) (AuditEvent, error)
	// List returns events matching q, newest first.
	List(ctx context.Context, q AuditQuery) ([]AuditEvent, error)
	// PruneOlderThan deletes up to limit of the oldest events from before
	// cutoff and returns how many it deleted.
	PruneOlderThan(ctx context.Context, cutoff time.Time, limit int) (int64, error)
}

// ValidateAuditEvent checks the fields every stored event must have.
func ValidateAuditEvent(e AuditEvent) error {
	switch {
	case !auditWord(e.Action, 64):
		return invalid("audit action %q", e.Action)
	case !auditWord(e.ActorKind, 32):
		return invalid("audit actor kind %q", e.ActorKind)
	case e.TargetKind != "" && !auditWord(e.TargetKind, 32):
		return invalid("audit target kind %q", e.TargetKind)
	case e.Outcome != AuditSuccess && e.Outcome != AuditFailure:
		return invalid("audit outcome %q", e.Outcome)
	case len(e.ActorID) > 128 || len(e.TargetID) > 128 || len(e.RequestID) > 128 || len(e.IPPrefix) > 64:
		return invalid("audit identifiers are too long")
	case len(e.Details) > MaxAuditDetails:
		return invalid("audit details are longer than %d bytes", MaxAuditDetails)
	}
	if len(e.Details) > 0 {
		var m map[string]json.RawMessage
		if err := json.Unmarshal(e.Details, &m); err != nil || m == nil {
			return invalid("audit details are not a JSON object")
		}
	}
	return nil
}

// auditWord reports whether s is lower-case letters, digits, dots and
// underscores, at most n bytes.
func auditWord(s string, n int) bool {
	if s == "" || len(s) > n {
		return false
	}
	return strings.IndexFunc(s, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '.' && r != '_'
	}) < 0
}

// NewAuditRecord fills the ID, the time (now when zero) and empty
// details of e, as an engine stores it.
func NewAuditRecord(e AuditEvent, now time.Time) AuditEvent {
	if e.ID == "" {
		e.ID = NewID("aud_")
	}
	if e.At.IsZero() {
		e.At = now
	}
	e.At = e.At.UTC().Truncate(time.Microsecond)
	if len(bytes.TrimSpace(e.Details)) == 0 {
		e.Details = []byte("{}")
	}
	return e
}

// NormalizeAuditQuery checks q and applies the default limit.
func NormalizeAuditQuery(q AuditQuery) (AuditQuery, error) {
	switch {
	case q.Limit == 0:
		q.Limit = 100
	case q.Limit < 0 || q.Limit > MaxAuditPage+1:
		return q, invalid("audit page size %d", q.Limit)
	}
	return q, nil
}

// pendingAudit holds the events WithAudit put in a context, until one
// write commits them.
type pendingAudit struct {
	mu     sync.Mutex
	events []AuditEvent
	err    error
	done   bool
}

type pendingKey struct{}

// WithAudit returns ctx carrying events for the next write a store method
// makes with it. The engine inserts them in that write's transaction, so
// they are stored exactly when the write commits; a failure to store them
// fails the write. Only the first committed write of the context takes
// them: pass the returned context to the one call they describe.
func WithAudit(ctx context.Context, events ...AuditEvent) context.Context {
	return context.WithValue(ctx, pendingKey{}, &pendingAudit{events: events})
}

// WithAuditError returns ctx whose next write fails with err, for events
// that could not be built: a write whose audit entry is wrong must not
// happen.
func WithAuditError(ctx context.Context, err error) context.Context {
	return context.WithValue(ctx, pendingKey{}, &pendingAudit{err: err})
}

// PendingAudit is the audit events a write must store, as an engine sees
// them.
type PendingAudit struct{ p *pendingAudit }

// PendingAuditFrom returns the events waiting in ctx, and false when
// there are none or they were already stored.
func PendingAuditFrom(ctx context.Context) (PendingAudit, bool) {
	p, ok := ctx.Value(pendingKey{}).(*pendingAudit)
	if !ok {
		return PendingAudit{}, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.done {
		return PendingAudit{}, false
	}
	return PendingAudit{p}, true
}

// Records returns the events ready to insert, with IDs and times filled
// from now. It returns the error WithAuditError set, or ErrInvalid when
// an event is not valid.
func (a PendingAudit) Records(now time.Time) ([]AuditEvent, error) {
	a.p.mu.Lock()
	defer a.p.mu.Unlock()
	if a.p.err != nil {
		return nil, a.p.err
	}
	for i, e := range a.p.events {
		if e.ID == "" {
			// The ID stays the same across retries of the write.
			a.p.events[i] = NewAuditRecord(e, now)
		}
		if err := ValidateAuditEvent(a.p.events[i]); err != nil {
			return nil, err
		}
	}
	return append([]AuditEvent(nil), a.p.events...), nil
}

// Done marks the events stored, after the write committed.
func (a PendingAudit) Done() {
	a.p.mu.Lock()
	defer a.p.mu.Unlock()
	a.p.done = true
}

// FillAuditTarget sets the target of waiting events that have none to id,
// for writes that create the record they describe, such as a new user
// whose ID the store assigns.
func FillAuditTarget(ctx context.Context, id string) {
	p, ok := ctx.Value(pendingKey{}).(*pendingAudit)
	if !ok {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for i := range p.events {
		if p.events[i].TargetID == "" && p.events[i].TargetKind != "" {
			p.events[i].TargetID = id
		}
	}
}

// MaxAuditPrune bounds one PruneOlderThan batch.
const MaxAuditPrune = 10_000

// ValidateAuditPrune checks a prune batch size.
func ValidateAuditPrune(limit int) error {
	if limit <= 0 || limit > MaxAuditPrune {
		return invalid("audit prune batch %d: want 1 to %d", limit, MaxAuditPrune)
	}
	return nil
}
