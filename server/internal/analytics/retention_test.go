package analytics

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// memSettings is a store.Settings in memory.
type memSettings map[string][]byte

func (m memSettings) Get(_ context.Context, key string) ([]byte, error) {
	v, ok := m[key]
	if !ok {
		return nil, store.ErrNotFound
	}
	return v, nil
}
func (m memSettings) Set(_ context.Context, key string, v []byte) error { m[key] = v; return nil }
func (m memSettings) Delete(_ context.Context, key string) error        { delete(m, key); return nil }

// TestRetentionDefaults: 7 days of minute rows, 90 of hour rows and 365
// of day rows when nothing is set; the defaults are valid; cutoffs fall
// on whole hours for minute rows and whole UTC days for the others.
func TestRetentionDefaults(t *testing.T) {
	rs := &RetentionSettings{Store: memSettings{}}
	got, err := rs.Get(context.Background())
	if err != nil || got != DefaultRetention || got != (Retention{7 * Day, 90 * Day, 365 * Day, 90 * Day}) {
		t.Fatalf("defaults = %+v %v", got, err)
	}
	if err := DefaultRetention.Validate(); err != nil {
		t.Fatal(err)
	}
	if f := rs.FixedFields(); len(f) != 0 {
		t.Fatalf("fixed = %v", f)
	}
	now := time.Date(2026, 5, 10, 13, 47, 12, 0, time.UTC)
	for level, want := range map[store.SummaryLevel]time.Time{
		store.LevelMinute: time.Date(2026, 5, 3, 13, 0, 0, 0, time.UTC),
		store.LevelHour:   time.Date(2026, 2, 9, 0, 0, 0, 0, time.UTC),
		store.LevelDay:    time.Date(2025, 5, 10, 0, 0, 0, 0, time.UTC),
	} {
		if c := DefaultRetention.Cutoff(level, now); !c.Equal(want) {
			t.Errorf("%s cutoff = %s, want %s", level, c, want)
		}
	}
}

// TestRetentionValidation: values outside the bounds and narrower levels
// kept longer than wider ones are refused; a fixed value can't be changed;
// a stored value that no longer fits with the environment is ignored.
func TestRetentionValidation(t *testing.T) {
	ctx := context.Background()
	var re *RetentionError
	for name, c := range map[string]struct {
		r          Retention
		field      string
		outOfRange bool
	}{
		"minute too short": {Retention{time.Minute, 90 * Day, 365 * Day, 0}, "minuteRetentionMs", true},
		"minute too long":  {Retention{91 * Day, 91 * Day, 365 * Day, 0}, "minuteRetentionMs", true},
		"hour too long":    {Retention{Day, 731 * Day, 3650 * Day, 0}, "hourRetentionMs", true},
		"day too long":     {Retention{Day, Day, 3651 * Day, 0}, "dayRetentionMs", true},
		"day zero":         {Retention{Day, Day, 0, 0}, "dayRetentionMs", true},
		"minute over hour": {Retention{10 * Day, 9 * Day, 365 * Day, 0}, "minuteRetentionMs", false},
		"hour over day":    {Retention{Day, 100 * Day, 99 * Day, 0}, "hourRetentionMs", false},
		"sub-millisecond":  {Retention{time.Hour + time.Microsecond, Day, Day, 0}, "minuteRetentionMs", true},
	} {
		err := c.r.Validate()
		if !errors.As(err, &re) || re.Field != c.field || re.OutOfRange != c.outOfRange {
			t.Errorf("%s: %v, want %s (out of range %v)", name, err, c.field, c.outOfRange)
		}
	}
	if err := (Retention{Minute: time.Hour, Hour: Day, Day: Day}).Validate(); err != nil {
		t.Errorf("shortest valid retention: %v", err)
	}

	kv := memSettings{}
	rs := &RetentionSettings{Store: kv, Fixed: Retention{Hour: 30 * Day}}
	if f := rs.FixedFields(); len(f) != 1 || f[0] != "hourRetentionMs" {
		t.Fatalf("fixed = %v", f)
	}
	h := 40 * Day
	var fixed *RetentionFixedError
	if _, err := rs.Update(ctx, RetentionPatch{Hour: &h}); !errors.As(err, &fixed) || !errors.Is(err, ErrRetentionFixed) || fixed.Field != "hourRetentionMs" {
		t.Fatalf("changing a fixed value = %v", err)
	}
	m := 31 * Day
	if _, err := rs.Update(ctx, RetentionPatch{Minute: &m}); !errors.As(err, &re) || re.OutOfRange {
		t.Fatalf("minute over the fixed hour = %v", err)
	}
	if _, ok := kv[RetentionKey]; ok {
		t.Fatal("a refused change was stored")
	}
	m = 3 * Day
	got, err := rs.Update(ctx, RetentionPatch{Minute: &m})
	if err != nil || got != (Retention{3 * Day, 30 * Day, 365 * Day, 90 * Day}) {
		t.Fatalf("update = %+v %v", got, err)
	}
	// The environment later fixes a day retention below the stored hour
	// retention: the stored values are ignored rather than pruning stops.
	rs = &RetentionSettings{Store: kv}
	h = 200 * Day
	if _, err := rs.Update(ctx, RetentionPatch{Hour: &h}); err != nil {
		t.Fatal(err)
	}
	rs.Fixed = Retention{Day: 100 * Day}
	if got, err := rs.Get(ctx); err != nil || got != (Retention{7 * Day, 90 * Day, 100 * Day, 90 * Day}) {
		t.Fatalf("after the environment changed = %+v %v", got, err)
	}
	kv[RetentionKey] = []byte(`not json`)
	if got, err := rs.Get(ctx); err != nil || got.Minute != DefaultRetention.Minute {
		t.Fatalf("unreadable stored value = %+v %v", got, err)
	}
}
