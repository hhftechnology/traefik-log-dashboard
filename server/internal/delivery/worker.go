package delivery

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// Worker defaults (proposed in the plan; owner review).
const (
	// DefaultConcurrency is how many sends a worker runs at once; one
	// destination never has two at once.
	DefaultConcurrency = 4
	// DefaultPoll is how often a worker looks for due items.
	DefaultPoll = time.Second
	// DefaultLease is how long a claim holds. It outlasts a send, so a
	// lease only expires when its worker died or hung.
	DefaultLease = 2 * time.Minute
	// DefaultSendTimeout bounds one send.
	DefaultSendTimeout = 30 * time.Second
	// DefaultMaxAge is how long an item may wait to be delivered before it
	// fails as expired, so a notification is never sent long after the
	// alert it reports.
	DefaultMaxAge = 24 * time.Hour
	// DefaultShutdownGrace is how long shutdown lets sends in flight
	// finish before it cancels them.
	DefaultShutdownGrace = 10 * time.Second
)

// Worker claims due outbox items and sends them. Every process may run
// one; the store's claims give each item to one worker at a time.
type Worker struct {
	Store store.Store
	// Senders by destination type. A type without a sender is not
	// claimed: its items wait (and expire after MaxAge).
	Senders map[string]Sender
	// Owner names this worker in claims; empty picks a random one.
	Owner string
	// Concurrency, Poll, Lease, SendTimeout, MaxAttempts, MaxAge and
	// ShutdownGrace default to the constants above.
	Concurrency   int
	Poll          time.Duration
	Lease         time.Duration
	SendTimeout   time.Duration
	MaxAttempts   int
	MaxAge        time.Duration
	ShutdownGrace time.Duration
	Backoff       Backoff
	// Now returns the current time; nil means time.Now.
	Now    func() time.Time
	Logger *slog.Logger

	once sync.Once
}

func (w *Worker) init() {
	w.once.Do(func() {
		if w.Owner == "" {
			w.Owner = store.NewID("dlvw_")
		}
		if w.Concurrency <= 0 {
			w.Concurrency = DefaultConcurrency
		}
		if w.Poll <= 0 {
			w.Poll = DefaultPoll
		}
		if w.Lease <= 0 {
			w.Lease = DefaultLease
		}
		if w.SendTimeout <= 0 {
			w.SendTimeout = DefaultSendTimeout
		}
		if w.MaxAttempts <= 0 {
			w.MaxAttempts = DefaultMaxAttempts
		}
		if w.MaxAge == 0 {
			w.MaxAge = DefaultMaxAge
		}
		if w.ShutdownGrace <= 0 {
			w.ShutdownGrace = DefaultShutdownGrace
		}
		if w.Now == nil {
			w.Now = time.Now
		}
		if w.Logger == nil {
			w.Logger = slog.New(slog.DiscardHandler)
		}
	})
}

func (w *Worker) types() []string {
	out := make([]string, 0, len(w.Senders))
	for t, s := range w.Senders {
		if s != nil {
			out = append(out, t)
		}
	}
	slices.Sort(out)
	return out
}

// Run sends due items until ctx ends. Then it stops claiming, lets sends
// in flight finish within ShutdownGrace, cancels the rest (they become
// uncertain) and returns its claims that have not begun sending.
func (w *Worker) Run(ctx context.Context) {
	w.init()
	// Sends and their bookkeeping outlive ctx by the grace period.
	base := context.WithoutCancel(ctx)
	sendCtx, cancelSends := context.WithCancel(base)
	defer cancelSends()
	slots := make(chan struct{}, w.Concurrency)
	freed := make(chan struct{}, 1)
	var wg sync.WaitGroup
	t := time.NewTicker(w.Poll)
	defer t.Stop()
	for {
		if err := w.maintain(ctx); err != nil && ctx.Err() == nil {
			w.Logger.Warn("alert delivery sweep failed", "error", err)
		}
		if free := w.Concurrency - len(slots); free > 0 && ctx.Err() == nil {
			items, err := w.claim(ctx, free)
			if err != nil && ctx.Err() == nil {
				w.Logger.Warn("alert delivery claim failed", "error", err)
			}
			for _, it := range items {
				slots <- struct{}{}
				wg.Go(func() {
					defer func() {
						<-slots
						select {
						case freed <- struct{}{}:
						default:
						}
					}()
					w.process(ctx, sendCtx, base, it)
				})
			}
		}
		select {
		case <-ctx.Done():
			w.shutdown(base, &wg, cancelSends)
			return
		case <-t.C:
		case <-freed:
		}
	}
}

func (w *Worker) shutdown(base context.Context, wg *sync.WaitGroup, cancelSends context.CancelFunc) {
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(w.ShutdownGrace):
		cancelSends()
		<-done
	}
	rctx, cancel := context.WithTimeout(base, 5*time.Second)
	defer cancel()
	if n, err := w.Store.Outbox().Release(rctx, w.Owner, w.Now()); err != nil {
		w.Logger.Warn("alert delivery could not release its claims", "error", err)
	} else if n > 0 {
		w.Logger.Info("alert delivery released claims on shutdown", "items", n)
	}
}

// Step sweeps, claims up to Concurrency due items and sends them, and
// returns how many it sent. Tests drive a worker with it.
func (w *Worker) Step(ctx context.Context) (int, error) {
	w.init()
	if err := w.maintain(ctx); err != nil {
		return 0, err
	}
	items, err := w.claim(ctx, w.Concurrency)
	if err != nil {
		return 0, err
	}
	var wg sync.WaitGroup
	for _, it := range items {
		wg.Go(func() { w.process(ctx, ctx, ctx, it) })
	}
	wg.Wait()
	return len(items), nil
}

func (w *Worker) claim(ctx context.Context, n int) ([]store.ClaimedItem, error) {
	types := w.types()
	if len(types) == 0 {
		return nil, nil
	}
	return w.Store.Outbox().Claim(ctx, store.OutboxClaim{Owner: w.Owner, Now: w.Now(), Lease: w.Lease, Limit: n, Types: types})
}

// maintain sweeps the outbox and sends uncertain items of idempotent
// channels again.
func (w *Worker) maintain(ctx context.Context) error {
	r, err := w.Store.Outbox().Sweep(ctx, w.Now(), w.MaxAge)
	if err != nil {
		return err
	}
	if r != (store.SweepResult{}) {
		w.Logger.Info("alert delivery sweep", "released", r.Released, "uncertain", r.Uncertain,
			"cancelled", r.Cancelled, "expired", r.Expired)
	}
	var idem []string
	for t, s := range w.Senders {
		if s != nil && idempotent(s) {
			idem = append(idem, t)
		}
	}
	if len(idem) == 0 {
		return nil
	}
	items, err := w.Store.Outbox().List(ctx, store.OutboxQuery{State: store.OutboxUncertain, Limit: 100})
	if err != nil {
		return err
	}
	for _, it := range items {
		if it.Attempts >= w.MaxAttempts {
			continue
		}
		d, err := w.Store.Destinations().Get(ctx, it.DestinationID)
		if err != nil || !slices.Contains(idem, d.Type) {
			continue
		}
		if err := w.Store.Outbox().Requeue(ctx, it.ID, w.Now()); err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		w.Logger.Info("alert delivery resends an uncertain item with its idempotency key", "item", it.ID,
			"destination", it.DestinationID)
	}
	return nil
}

// process sends one claimed item and records the attempt. stop ends when
// the worker stops: an item not begun by then is left for Release.
// sendCtx is cancelled when the shutdown grace runs out. Store writes use
// base so they are recorded after stop.
func (w *Worker) process(stop, sendCtx, base context.Context, ci store.ClaimedItem) {
	it, dest := ci.Item, ci.Destination
	if stop.Err() != nil {
		return
	}
	sender := w.Senders[dest.Type]
	log := w.Logger.With("item", it.ID, "destination", dest.ID, "type", dest.Type)
	started := w.Now()
	attempt, err := w.Store.Outbox().Begin(base, it.ID, w.Owner, started)
	if err != nil {
		log.Warn("alert delivery lost its claim before sending", "error", err)
		return
	}
	var res Result
	if sender == nil {
		res = Result{Outcome: Permanent, Err: errNoSender}
	} else {
		sctx, cancel := context.WithTimeout(sendCtx, w.SendTimeout)
		res = sender.Send(sctx, Message{ItemID: it.ID, IdempotencyKey: it.IdempotencyKey, Attempt: attempt,
			Destination: dest, Event: ci.Event})
		cancel()
	}
	finished := w.Now()
	f := store.OutboxFinish{ID: it.ID, Owner: w.Owner, Attempt: store.DeliveryAttempt{ItemID: it.ID, Attempt: attempt,
		StartedAt: started, FinishedAt: finished, StatusClass: statusClass(res, sendCtx),
		Error: Redact(res.Err, secretsOf(dest.URL)...)}}
	switch {
	case res.Outcome == Success:
		f.State, f.Attempt.Outcome, f.Attempt.Error = store.OutboxSucceeded, store.AttemptSuccess, ""
	case sendCtx.Err() != nil:
		// Shutdown cut the send short: the receiver may have it.
		f.State, f.Attempt.Outcome = store.OutboxUncertain, store.AttemptUncertain
		if f.Attempt.Error == "" {
			f.Attempt.Error = "send cancelled at shutdown"
		}
	case res.Outcome == Permanent:
		f.State, f.Attempt.Outcome = store.OutboxPermanent, store.AttemptPermanent
	case attempt >= w.MaxAttempts:
		f.State, f.Attempt.Outcome = store.OutboxPermanent, store.AttemptRetryable
		f.Attempt.Error = fmt.Sprintf("gave up after %d attempts: %s", attempt, f.Attempt.Error)
		if len(f.Attempt.Error) > maxErrorLen {
			f.Attempt.Error = f.Attempt.Error[:maxErrorLen]
		}
	default:
		f.State, f.Attempt.Outcome = store.OutboxRetryable, store.AttemptRetryable
		f.NextAttemptAt = finished.Add(w.Backoff.Delay(attempt, res.RetryAfter))
	}
	if err := w.Store.Outbox().Finish(base, f); err != nil {
		log.Warn("alert delivery could not record an attempt", "attempt", attempt, "error", err)
		return
	}
	if f.State == store.OutboxSucceeded {
		log.Debug("alert delivered", "attempt", attempt)
		return
	}
	log.Warn("alert delivery attempt failed", "attempt", attempt, "state", f.State, "class", f.Attempt.StatusClass,
		"error", f.Attempt.Error)
}

func statusClass(res Result, sendCtx context.Context) string {
	switch {
	case res.StatusCode >= 100 && res.StatusCode < 600:
		return fmt.Sprintf("%dxx", res.StatusCode/100)
	case sendCtx.Err() != nil:
		return "canceled"
	case errors.Is(res.Err, context.DeadlineExceeded):
		return "timeout"
	case res.Err != nil:
		return "network"
	}
	return "none"
}
