package analytics

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// Day is 24 hours; summary days are UTC days.
const Day = 24 * time.Hour

// Retention says how long the summaries of each level are kept (#212).
// Narrower levels keep their rows for less time than wider ones, so every
// pruned row's counts are still held by a wider row. AlertHistory is how
// long triggered alerts and their deliveries are kept (T13.4); it is
// independent of the summary levels, and zero means the default.
type Retention struct {
	Minute, Hour, Day time.Duration
	AlertHistory      time.Duration
}

// DefaultRetention is the retention used when neither the environment nor
// an administrator set one: 7 days of minute rows, 90 of hour rows, a year
// of day rows and 90 days of alert history.
var DefaultRetention = Retention{Minute: 7 * Day, Hour: 90 * Day, Day: 365 * Day, AlertHistory: 90 * Day}

// AlertHistoryBounds are the shortest and longest alert history retention.
var AlertHistoryBounds = [2]time.Duration{Day, 3650 * Day}

// AlertHistoryField is the settings field of the alert history retention.
const AlertHistoryField = "alertHistoryRetentionMs"

// History returns the alert history retention, the default when unset.
func (r Retention) History() time.Duration {
	if r.AlertHistory == 0 {
		return DefaultRetention.AlertHistory
	}
	return r.AlertHistory
}

// RetentionBounds are the shortest and longest retention of each level.
var RetentionBounds = map[store.SummaryLevel][2]time.Duration{
	store.LevelMinute: {time.Hour, 90 * Day},
	store.LevelHour:   {Day, 730 * Day},
	store.LevelDay:    {Day, 3650 * Day},
}

// RetentionFields are the settings' field names, by level.
var RetentionFields = map[store.SummaryLevel]string{
	store.LevelMinute: "minuteRetentionMs",
	store.LevelHour:   "hourRetentionMs",
	store.LevelDay:    "dayRetentionMs",
}

// For returns the retention of level.
func (r Retention) For(level store.SummaryLevel) time.Duration {
	switch level {
	case store.LevelMinute:
		return r.Minute
	case store.LevelHour:
		return r.Hour
	case store.LevelDay:
		return r.Day
	}
	return 0
}

// with returns r with the retention of level set to d.
func (r Retention) with(level store.SummaryLevel, d time.Duration) Retention {
	switch level {
	case store.LevelMinute:
		r.Minute = d
	case store.LevelHour:
		r.Hour = d
	case store.LevelDay:
		r.Day = d
	}
	return r
}

// RetentionError is a retention that cannot be used. OutOfRange means a
// value is outside RetentionBounds; otherwise the levels are out of order.
type RetentionError struct {
	Field      string
	OutOfRange bool
	Reason     string
}

func (e *RetentionError) Error() string { return e.Field + ": " + e.Reason }

// Validate checks every value against RetentionBounds and that minute
// rows are kept no longer than hour rows, and hour rows no longer than
// day rows.
func (r Retention) Validate() error {
	for _, level := range store.Levels {
		b, d := RetentionBounds[level], r.For(level)
		if d < b[0] || d > b[1] || d%time.Millisecond != 0 {
			return &RetentionError{Field: RetentionFields[level], OutOfRange: true,
				Reason: fmt.Sprintf("want %d to %d milliseconds", b[0].Milliseconds(), b[1].Milliseconds())}
		}
	}
	if d := r.AlertHistory; d != 0 && (d < AlertHistoryBounds[0] || d > AlertHistoryBounds[1] || d%time.Millisecond != 0) {
		return &RetentionError{Field: AlertHistoryField, OutOfRange: true,
			Reason: fmt.Sprintf("want %d to %d milliseconds", AlertHistoryBounds[0].Milliseconds(), AlertHistoryBounds[1].Milliseconds())}
	}
	if r.Minute > r.Hour {
		return &RetentionError{Field: RetentionFields[store.LevelMinute], Reason: "minute rows can't be kept longer than hour rows"}
	}
	if r.Hour > r.Day {
		return &RetentionError{Field: RetentionFields[store.LevelHour], Reason: "hour rows can't be kept longer than day rows"}
	}
	return nil
}

// Cutoff is the start before which level's rows are pruned at now. It is
// a whole hour for minute rows and a whole UTC day for hour and day rows,
// so a pruned row's wider row covers a period that ended long ago.
func (r Retention) Cutoff(level store.SummaryLevel, now time.Time) time.Time {
	t := now.Add(-r.For(level))
	if level == store.LevelMinute {
		return Floor(t, time.Hour)
	}
	return Floor(t, Day)
}

// pruneBefore is the bound a cycle prunes target to at now. Coverage is
// kept as long as day rows, since every level's reads use it.
func (r Retention) pruneBefore(target store.PruneTarget, now time.Time) time.Time {
	if target == store.PruneCoverage {
		return r.Cutoff(store.LevelDay, now)
	}
	return r.Cutoff(store.SummaryLevel(target), now)
}

// RetentionKey is the settings key the administrator's retention is
// stored under.
const RetentionKey = "retention"

// ErrRetentionFixed means a retention value is set by an environment
// variable and cannot be changed through the API.
var ErrRetentionFixed = errors.New("analytics: retention value is fixed by the environment")

// RetentionFixedError names the field the environment fixes. It matches
// ErrRetentionFixed.
type RetentionFixedError struct{ Field string }

func (e *RetentionFixedError) Error() string { return ErrRetentionFixed.Error() + ": " + e.Field }

// Unwrap returns ErrRetentionFixed.
func (e *RetentionFixedError) Unwrap() error { return ErrRetentionFixed }

// RetentionPatch changes the values that are not nil.
type RetentionPatch struct {
	Minute, Hour, Day *time.Duration
	AlertHistory      *time.Duration
}

func (p RetentionPatch) get(level store.SummaryLevel) *time.Duration {
	switch level {
	case store.LevelMinute:
		return p.Minute
	case store.LevelHour:
		return p.Hour
	case store.LevelDay:
		return p.Day
	}
	return nil
}

// RetentionSettings reads and changes the retention. A level fixed by the
// environment always has that value; the others come from the stored
// settings, or DefaultRetention.
type RetentionSettings struct {
	Store store.Settings
	// Fixed holds the levels set by the environment; zero means not set.
	// Load has checked that Fixed with the defaults is valid.
	Fixed Retention
}

// FixedFields names the levels the environment sets, in level order.
func (s *RetentionSettings) FixedFields() []string {
	var out []string
	for _, level := range store.Levels {
		if s.Fixed.For(level) != 0 {
			out = append(out, RetentionFields[level])
		}
	}
	if s.Fixed.AlertHistory != 0 {
		out = append(out, AlertHistoryField)
	}
	return out
}

// base is DefaultRetention with the environment's values.
func (s *RetentionSettings) base() Retention {
	r := DefaultRetention
	for _, level := range store.Levels {
		if d := s.Fixed.For(level); d != 0 {
			r = r.with(level, d)
		}
	}
	if s.Fixed.AlertHistory != 0 {
		r.AlertHistory = s.Fixed.AlertHistory
	}
	return r
}

// storedRetention is the stored settings value.
type storedRetention struct {
	MinuteMs *int64 `json:"minuteRetentionMs,omitempty"`
	HourMs   *int64 `json:"hourRetentionMs,omitempty"`
	DayMs    *int64 `json:"dayRetentionMs,omitempty"`
	// AlertHistoryMs is kept apart from the levels' order (T13.4).
	AlertHistoryMs *int64 `json:"alertHistoryRetentionMs,omitempty"`
}

func (v storedRetention) ms(level store.SummaryLevel) *int64 {
	switch level {
	case store.LevelMinute:
		return v.MinuteMs
	case store.LevelHour:
		return v.HourMs
	}
	return v.DayMs
}

// Get returns the retention in effect. A stored value that no longer fits
// with the environment's values (they changed since it was saved) is
// ignored, with every other stored value, rather than stopping pruning.
func (s *RetentionSettings) Get(ctx context.Context) (Retention, error) {
	base := s.base()
	raw, err := s.Store.Get(ctx, RetentionKey)
	if errors.Is(err, store.ErrNotFound) {
		return base, nil
	}
	if err != nil {
		return Retention{}, err
	}
	var v storedRetention
	if err := json.Unmarshal(raw, &v); err != nil {
		return base, nil //nolint:nilerr // an unreadable value means the defaults, as when none is stored
	}
	r := base
	for _, level := range store.Levels {
		if ms := v.ms(level); ms != nil && s.Fixed.For(level) == 0 {
			r = r.with(level, time.Duration(*ms)*time.Millisecond)
		}
	}
	if ms := v.AlertHistoryMs; ms != nil && s.Fixed.AlertHistory == 0 {
		r.AlertHistory = time.Duration(*ms) * time.Millisecond
	}
	if r.Validate() != nil {
		return base, nil
	}
	return r, nil
}

// Update applies p and stores the result. It returns a
// *RetentionFixedError for a level the environment sets, and a
// *RetentionError when the result is not valid; nothing is stored then.
// The change takes effect at the next prune cycle.
func (s *RetentionSettings) Update(ctx context.Context, p RetentionPatch) (Retention, error) {
	for _, level := range store.Levels {
		if p.get(level) != nil && s.Fixed.For(level) != 0 {
			return Retention{}, &RetentionFixedError{Field: RetentionFields[level]}
		}
	}
	if p.AlertHistory != nil && s.Fixed.AlertHistory != 0 {
		return Retention{}, &RetentionFixedError{Field: AlertHistoryField}
	}
	r, err := s.Get(ctx)
	if err != nil {
		return Retention{}, err
	}
	for _, level := range store.Levels {
		if d := p.get(level); d != nil {
			r = r.with(level, *d)
		}
	}
	if p.AlertHistory != nil {
		r.AlertHistory = *p.AlertHistory
	}
	if err := r.Validate(); err != nil {
		return Retention{}, err
	}
	var v storedRetention
	for _, level := range store.Levels {
		if s.Fixed.For(level) != 0 {
			continue
		}
		ms := r.For(level).Milliseconds()
		switch level {
		case store.LevelMinute:
			v.MinuteMs = &ms
		case store.LevelHour:
			v.HourMs = &ms
		case store.LevelDay:
			v.DayMs = &ms
		}
	}
	if s.Fixed.AlertHistory == 0 {
		ms := r.History().Milliseconds()
		v.AlertHistoryMs = &ms
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return Retention{}, err
	}
	if err := s.Store.Set(ctx, RetentionKey, raw); err != nil {
		return Retention{}, err
	}
	return r, nil
}

// Pruning defaults.
const (
	// PruneBatchRows is the most rows one prune transaction deletes.
	// Measured with minute rows of about 30 KB: on SQLite a batch of 5,000
	// held the single writer for about 575 ms and delayed an ingest batch
	// as long, 1,000 about 170 ms, 500 about 100 ms (ingest alone: 18 ms).
	// PostgreSQL stayed under 40 ms at every size. 500 still prunes
	// thousands of rows a second, far more than a day adds.
	PruneBatchRows = 500
	// PrunePause is the wait between two full batches, so ingest batches
	// get the SQLite writer between them.
	PrunePause = 50 * time.Millisecond
	// PruneEvery is the time between two prune cycles.
	PruneEvery = 10 * time.Minute
	// PruneFirstAfter is how long after start the first cycle runs.
	PruneFirstAfter = time.Minute
)

// Pruner deletes summary rows and coverage spans older than the
// retention, in short batches, without stopping ingestion. Minute and hour
// rows go only once their wider row exists (rollups are written in the
// same transaction as the minute rows, so committed and complete are the
// same thing here), so hour and day totals never change. A cycle that
// stops, from a kill or a store outage, resumes at the agent it was on;
// deleting is idempotent and each batch's count commits with it, so no
// row is deleted or counted twice. Summaries hold their dimensions inside
// the row, so no dimension row is left behind.
type Pruner struct {
	Store store.Summaries
	// History, when set, also prunes triggered alerts older than the
	// alert history retention whose deliveries no longer wait (T13.4).
	History store.AlertHistory
	// Retention returns the retention; it is read at the start of every
	// cycle, so a change takes effect at the next one.
	Retention func(ctx context.Context) (Retention, error)
	// Now is the clock; nil is time.Now.
	Now func() time.Time
	// BatchRows, Pause, Every and FirstAfter default to PruneBatchRows,
	// PrunePause, PruneEvery and PruneFirstAfter.
	BatchRows  int
	Pause      time.Duration
	Every      time.Duration
	FirstAfter time.Duration
	Logger     *slog.Logger
	// AfterBatch, when set, is called after every batch with how many
	// rows it deleted (tests and measurements).
	AfterBatch func(target store.PruneTarget, agentID string, n int)
}

// PruneReport says what a cycle deleted, by target.
type PruneReport struct {
	Deleted map[store.PruneTarget]int
}

func (p *Pruner) now() time.Time {
	if p.Now == nil {
		return time.Now().UTC()
	}
	return p.Now().UTC()
}

func orDefault[T int | time.Duration](v, def T) T {
	if v <= 0 {
		return def
	}
	return v
}

// Run prunes every Every, the first time after FirstAfter, until ctx
// ends. A failed cycle is logged and the next one resumes where it
// stopped.
func (p *Pruner) Run(ctx context.Context) {
	wait := orDefault(p.FirstAfter, PruneFirstAfter)
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = orDefault(p.Every, PruneEvery)
		rep, err := p.Cycle(ctx)
		if p.Logger == nil {
			continue
		}
		if err != nil && ctx.Err() == nil {
			p.Logger.Warn("summary pruning stopped; the next cycle resumes it", "err", err.Error())
			continue
		}
		if n := rep.total(); n > 0 {
			p.Logger.Info("summaries pruned", "rows", n)
		}
	}
}

func (r PruneReport) total() int {
	n := 0
	for _, v := range r.Deleted {
		n += v
	}
	return n
}

// Cycle prunes every target once: minute rows, then hour rows, then day
// rows, then coverage spans.
func (p *Pruner) Cycle(ctx context.Context) (PruneReport, error) {
	rep := PruneReport{Deleted: map[store.PruneTarget]int{}}
	r, err := p.Retention(ctx)
	if err != nil {
		return rep, fmt.Errorf("retention settings: %w", err)
	}
	now := p.now()
	for _, target := range store.PruneTargets {
		n, err := p.prune(ctx, target, r.pruneBefore(target, now))
		rep.Deleted[target] = n
		if err != nil {
			return rep, fmt.Errorf("pruning %s: %w", target, err)
		}
		if err := p.Store.FinishPrune(ctx, target, now); err != nil {
			return rep, fmt.Errorf("pruning %s: %w", target, err)
		}
	}
	if p.History != nil {
		n, err := p.pruneHistory(ctx, now.Add(-r.History()))
		rep.Deleted[PruneAlertHistory] = n
		if err != nil {
			return rep, fmt.Errorf("pruning %s: %w", PruneAlertHistory, err)
		}
	}
	return rep, nil
}

// PruneAlertHistory is the report key of pruned alert events. It is not a
// summary target, so it keeps no resume state: each cycle deletes
// everything before the cutoff again, which is idempotent.
const PruneAlertHistory store.PruneTarget = "alert_history"

// pruneHistory deletes triggered alerts created before before, in batches
// with a pause between full ones. Events with a delivery that still waits
// are kept until it ends; the next cycle prunes them.
func (p *Pruner) pruneHistory(ctx context.Context, before time.Time) (int, error) {
	batch, pause := orDefault(p.BatchRows, PruneBatchRows), orDefault(p.Pause, PrunePause)
	total := 0
	for {
		n, err := p.History.Prune(ctx, before, batch)
		total += n
		if err != nil {
			return total, err
		}
		if p.AfterBatch != nil {
			p.AfterBatch(PruneAlertHistory, "", n)
		}
		if n < batch {
			return total, nil
		}
		select {
		case <-ctx.Done():
			return total, ctx.Err()
		case <-time.After(pause):
		}
	}
}

// prune deletes target's rows before before, agent by agent, resuming at
// the agent a stopped cycle was on.
func (p *Pruner) prune(ctx context.Context, target store.PruneTarget, before time.Time) (int, error) {
	batch, pause := orDefault(p.BatchRows, PruneBatchRows), orDefault(p.Pause, PrunePause)
	st, err := p.Store.PruneState(ctx, target)
	if err != nil {
		return 0, err
	}
	agent, ok := st.Agent, st.Agent != ""
	if !ok {
		if agent, ok, err = p.Store.NextPruneAgent(ctx, target, ""); err != nil {
			return 0, err
		}
	}
	total := 0
	for ok {
		for {
			n, err := p.Store.PruneBatch(ctx, target, agent, before, batch)
			if err != nil {
				return total, err
			}
			total += n
			if p.AfterBatch != nil {
				p.AfterBatch(target, agent, n)
			}
			if err := ctx.Err(); err != nil {
				return total, err
			}
			if n < batch {
				break
			}
			select {
			case <-ctx.Done():
				return total, ctx.Err()
			case <-time.After(pause):
			}
		}
		if agent, ok, err = p.Store.NextPruneAgent(ctx, target, agent); err != nil {
			return total, err
		}
	}
	return total, nil
}

// OldestAvailable returns, for each level that has rows, the earliest
// time a query can read at that level: the oldest row's start, or the
// level's cutoff when rows older than it still wait for the next cycle.
func OldestAvailable(ctx context.Context, sums store.Summaries, r Retention, now time.Time) (map[store.SummaryLevel]time.Time, error) {
	out := map[store.SummaryLevel]time.Time{}
	for _, level := range store.Levels {
		target := store.PruneTarget(level)
		var oldest time.Time
		found := false
		agent, ok, err := sums.NextPruneAgent(ctx, target, "")
		for ok && err == nil {
			t, has, oerr := sums.Oldest(ctx, level, agent)
			if oerr != nil {
				return nil, oerr
			}
			if has && (!found || t.Before(oldest)) {
				oldest, found = t, true
			}
			agent, ok, err = sums.NextPruneAgent(ctx, target, agent)
		}
		if err != nil {
			return nil, err
		}
		if !found {
			continue
		}
		if cut := r.Cutoff(level, now); oldest.Before(cut) {
			oldest = cut
		}
		out[level] = oldest
	}
	return out, nil
}
