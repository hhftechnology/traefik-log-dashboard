package analytics

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/logging"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

var errStoreDown = errors.New("store down")

// TestStoredSummaryRefused checks that a stored value that contradicts
// itself is refused rather than added to the totals.
func TestStoredSummaryRefused(t *testing.T) {
	s := NewSummary()
	for i := range 3 {
		s.Add(Record{Status: 200, HasStatus: true, DurationMs: int64(i * 10), HasDuration: true, Format: "json"})
	}
	good, err := json.Marshal(s.Latency)
	if err != nil {
		t.Fatal(err)
	}
	var h Histogram
	if err := json.Unmarshal(good, &h); err != nil || !h.equal(&s.Latency) {
		t.Fatalf("round trip = %+v, %v; want %+v", h, err, s.Latency)
	}
	for name, raw := range map[string]string{
		"not an object":    `[]`,
		"bin out of range": `{"n":1,"b":[[4294967296,1]]}`,
		"negative bin":     `{"n":1,"b":[[1,-1]]}`,
		"count differs":    `{"n":5,"b":[[1,1]]}`,
	} {
		if err := json.Unmarshal([]byte(raw), &h); err == nil {
			t.Errorf("histogram, %s: accepted", name)
		}
	}
	var k TopK
	if err := json.Unmarshal([]byte(`"text"`), &k); err == nil {
		t.Error("top list: text accepted")
	}
	for name, raw := range map[string]string{
		"not JSON": `{`, "unknown version": `{"v":9999}`,
	} {
		if _, err := Decode([]byte(raw)); err == nil {
			t.Errorf("summary, %s: accepted", name)
		}
	}
	if err := s.Check(); err != nil {
		t.Fatalf("a good summary = %v", err)
	}
	many := s.Clone()
	many.Latency.Count = many.Requests + 1
	if many.Check() == nil {
		t.Error("more latencies than requests passed the check")
	}
	short := s.Clone()
	short.Routers = TopK{}
	if short.Check() == nil {
		t.Error("a dimension that does not add up passed the check")
	}
}

// TestOddRecordValues checks records at the edge of what an agent sends.
func TestOddRecordValues(t *testing.T) {
	s := NewSummary()
	s.Add(Record{Status: 42, HasStatus: true, DurationMs: -1, HasDuration: true, Historical: true, Format: "future"})
	s.Add(Record{})
	if s.Status[StatusOther] != 2 || s.Historical != 1 || s.NoTimestamp != 2 || s.Latency.Count != 0 {
		t.Errorf("summary = %+v", s)
	}
	if want := map[string]int64{"other": 1, NotAvailable: 1}; !reflect.DeepEqual(s.Formats, want) {
		t.Errorf("formats = %v, want %v", s.Formats, want)
	}
	var zero Histogram
	zero.Add(0)
	zero.Add(0)
	if v, ok := zero.Quantile(0.5); v != 0 || !ok {
		t.Errorf("median of zeros = %v, %v", v, ok)
	}
	// A long key is cut on a character, not in the middle of one.
	if got := keyOf(strings.Repeat("é", MaxKeyLength)); len(got) > MaxKeyLength || strings.Trim(got, "é") != "" {
		t.Errorf("cut key is %d bytes and ends %q", len(got), got[len(got)-4:])
	}
	if s.Approximate() {
		t.Error("two records are approximate")
	}
	for i := range 5000 {
		s.Add(Record{Path: "/synthetic/" + time.Duration(i).String()})
	}
	if !s.Approximate() {
		t.Error("5,000 paths are exact")
	}
}

func TestAlertHistoryRetention(t *testing.T) {
	ctx := context.Background()
	if got := (Retention{}).History(); got != DefaultRetention.AlertHistory {
		t.Errorf("unset alert history = %v", got)
	}
	if got := DefaultRetention.For("synthetic"); got != 0 {
		t.Errorf("unknown level = %v", got)
	}
	if got := (RetentionPatch{}).get("synthetic"); got != nil {
		t.Errorf("unknown level's change = %v", got)
	}

	short, month := time.Minute, 30*Day
	free := &RetentionSettings{Store: memSettings{}}
	_, err := free.Update(ctx, RetentionPatch{AlertHistory: &short})
	var re *RetentionError
	if !errors.As(err, &re) || re.Field != AlertHistoryField || !re.OutOfRange || !strings.HasPrefix(err.Error(), AlertHistoryField+": ") {
		t.Errorf("one minute of alert history = %v", err)
	}
	if r, err := free.Update(ctx, RetentionPatch{AlertHistory: &month}); err != nil || r.AlertHistory != month {
		t.Errorf("30 days = %+v, %v", r, err)
	}

	fixed := &RetentionSettings{Store: memSettings{}, Fixed: Retention{AlertHistory: month}}
	if got := fixed.FixedFields(); !reflect.DeepEqual(got, []string{AlertHistoryField}) {
		t.Errorf("fixed fields = %v", got)
	}
	if r, err := fixed.Get(ctx); err != nil || r.AlertHistory != month {
		t.Errorf("fixed retention = %+v, %v", r, err)
	}
	_, err = fixed.Update(ctx, RetentionPatch{AlertHistory: &month})
	if !errors.Is(err, ErrRetentionFixed) || !strings.HasSuffix(err.Error(), AlertHistoryField) {
		t.Errorf("change of a fixed value = %v", err)
	}
}

// brokenSettings fails every write.
type brokenSettings struct{ memSettings }

func (brokenSettings) Set(context.Context, string, []byte) error { return errStoreDown }

func TestRetentionNotStored(t *testing.T) {
	month := 30 * Day
	rs := &RetentionSettings{Store: brokenSettings{memSettings{}}}
	if _, err := rs.Update(context.Background(), RetentionPatch{Minute: &month}); !errors.Is(err, errStoreDown) {
		t.Errorf("update with the store down = %v", err)
	}
}

// pruneStore has one agent with rows left to prune, and fails at the
// named call.
type pruneStore struct {
	store.Summaries
	rows   int
	failAt string
}

func (s *pruneStore) fail(call string) error {
	if s.failAt == call {
		return errStoreDown
	}
	return nil
}

func (s *pruneStore) PruneState(context.Context, store.PruneTarget) (store.PruneState, error) {
	return store.PruneState{}, s.fail("state")
}

func (s *pruneStore) NextPruneAgent(_ context.Context, _ store.PruneTarget, after string) (string, bool, error) {
	if after != "" {
		return "", false, s.fail("next")
	}
	return "a1", true, s.fail("first")
}

func (s *pruneStore) PruneBatch(_ context.Context, _ store.PruneTarget, _ string, _ time.Time, limit int) (int, error) {
	if err := s.fail("batch"); err != nil {
		return 0, err
	}
	n := min(limit, s.rows)
	s.rows -= n
	return n, nil
}

func (s *pruneStore) FinishPrune(context.Context, store.PruneTarget, time.Time) error {
	return s.fail("finish")
}

type alertHistory struct {
	store.AlertHistory
	rows int
	err  error
}

func (h *alertHistory) Prune(_ context.Context, _ time.Time, limit int) (int, error) {
	n := min(limit, h.rows)
	h.rows -= n
	return n, h.err
}

func keepDefaults(context.Context) (Retention, error) { return DefaultRetention, nil }

func TestPruneCycle(t *testing.T) {
	ctx := context.Background()
	p := &Pruner{Store: &pruneStore{rows: 5}, History: &alertHistory{rows: 3}, Retention: keepDefaults, BatchRows: 2, Pause: time.Nanosecond}
	rep, err := p.Cycle(ctx)
	if err != nil || rep.total() != 8 || rep.Deleted[PruneAlertHistory] != 3 {
		t.Fatalf("cycle = %+v, %v; want 5 summary rows and 3 alerts", rep, err)
	}
	for _, call := range []string{"state", "first", "batch", "next", "finish"} {
		p := &Pruner{Store: &pruneStore{rows: 1, failAt: call}, Retention: keepDefaults}
		if _, err := p.Cycle(ctx); !errors.Is(err, errStoreDown) {
			t.Errorf("cycle failing at %s = %v", call, err)
		}
	}
	p = &Pruner{Store: &pruneStore{}, History: &alertHistory{err: errStoreDown}, Retention: keepDefaults}
	if _, err := p.Cycle(ctx); !errors.Is(err, errStoreDown) {
		t.Errorf("cycle with the alert history down = %v", err)
	}
	p = &Pruner{Store: &pruneStore{}, Retention: func(context.Context) (Retention, error) { return Retention{}, errStoreDown }}
	if _, err := p.Cycle(ctx); !errors.Is(err, errStoreDown) {
		t.Errorf("cycle without the settings = %v", err)
	}
	// A stop between two batches ends the cycle with what was deleted.
	for name, p := range map[string]*Pruner{
		"summaries": {Store: &pruneStore{rows: 100}},
		"alerts":    {Store: &pruneStore{}, History: &alertHistory{rows: 100}},
	} {
		stop, cancel := context.WithCancel(ctx)
		p.Retention, p.BatchRows, p.Pause = keepDefaults, 2, time.Hour
		p.AfterBatch = func(_ store.PruneTarget, _ string, n int) {
			if n > 0 {
				time.AfterFunc(5*time.Millisecond, cancel)
			}
		}
		if rep, err := p.Cycle(stop); !errors.Is(err, context.Canceled) || rep.total() != 2 {
			t.Errorf("%s: stopped cycle = %+v, %v", name, rep, err)
		}
		cancel()
	}
}

// TestPrunerRun checks that the pruner goes on after a failed cycle and
// says what it did.
func TestPrunerRun(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var logs strings.Builder
	cycles := 0
	p := &Pruner{Store: &pruneStore{rows: 1}, FirstAfter: time.Millisecond, Every: time.Millisecond, Logger: logging.New(&logs, slog.LevelInfo),
		Retention: func(context.Context) (Retention, error) {
			switch cycles++; cycles {
			case 1:
				return Retention{}, errStoreDown
			case 3:
				cancel()
			}
			return DefaultRetention, nil
		}}
	p.Run(ctx)
	if cycles < 3 {
		t.Fatalf("the pruner ran %d cycles", cycles)
	}
	for _, want := range []string{"summary pruning stopped", "summaries pruned"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("the log lacks %q: %s", want, logs.String())
		}
	}
	quiet, stop := context.WithCancel(context.Background())
	n := 0
	(&Pruner{Store: &pruneStore{}, FirstAfter: time.Millisecond, Every: time.Millisecond,
		Retention: func(context.Context) (Retention, error) {
			if n++; n == 2 {
				stop()
			}
			return DefaultRetention, nil
		}}).Run(quiet)
	if n < 2 {
		t.Errorf("without a log the pruner ran %d cycles", n)
	}
}
