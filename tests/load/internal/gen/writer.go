package gen

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// SeqRef names one record.
type SeqRef struct {
	Agent int
	Seq   uint64
}

// SeqRange is records From to To of one agent, inclusive.
type SeqRange struct {
	Agent    int
	From, To uint64
}

// Faults are deliberate defects for the oracle self-test and fault runs.
// They are never used in a steady run.
type Faults struct {
	// Drop: the ledger records the line as appended, but it is not
	// written. The oracle must report it missing.
	Drop []SeqRef
	// Dup: the line is written twice; the ledger records it once.
	Dup []SeqRef
	// Gap: the writer is stopped for these records. The ledger marks them
	// as a source gap: nothing is expected for them.
	Gap []SeqRange
}

func (f Faults) has(list []SeqRef, a int, seq uint64) bool {
	for _, r := range list {
		if r.Agent == a && r.Seq == seq {
			return true
		}
	}
	return false
}

func (f Faults) inGap(a int, seq uint64) bool {
	for _, g := range f.Gap {
		if g.Agent == a && seq >= g.From && seq <= g.To {
			return true
		}
	}
	return false
}

// LedgerRecord is one line of ledger-aNNN.jsonl.
type LedgerRecord struct {
	Agent        int       `json:"agent"`
	Seq          uint64    `json:"seq"`
	RequestID    string    `json:"request_id"`
	EventTime    time.Time `json:"event_time"`
	AppendMonoNS int64     `json:"append_mono_ns"`
	File         string    `json:"file"`
	Offset       int64     `json:"offset"`
	Len          int       `json:"len"`
	Kind         string    `json:"kind"`
	Format       string    `json:"format"`
	Service      string    `json:"service,omitempty"`
	Status       int       `json:"status,omitempty"`
	Bytes        int64     `json:"bytes,omitempty"`
	Late         bool      `json:"late,omitempty"`
	Appended     bool      `json:"appended"`
	SourceGap    bool      `json:"source_gap,omitempty"`
}

// AgentSummary counts what one agent wrote.
type AgentSummary struct {
	Agent      int     `json:"agent"`
	Rate       float64 `json:"rate"`
	Records    uint64  `json:"records"`
	Valid      uint64  `json:"valid"`
	Markers    uint64  `json:"markers"`
	Invalid    uint64  `json:"invalid"`
	Late       uint64  `json:"late"`
	Dropped    uint64  `json:"dropped"`
	Duplicated uint64  `json:"duplicated"`
	SourceGap  uint64  `json:"source_gap"`
	FileBytes  int64   `json:"file_bytes"`
}

// Summary is the run's result, also written to run.json.
type Summary struct {
	Seed         uint64         `json:"seed"`
	RunID        string         `json:"run_id"`
	Agents       int            `json:"agents"`
	TargetRPS    float64        `json:"target_rps"`
	Distribution string         `json:"distribution"`
	Format       string         `json:"format"`
	Start        time.Time      `json:"start"`
	Duration     string         `json:"duration"`
	Paced        bool           `json:"paced"`
	Elapsed      string         `json:"elapsed"`
	Records      uint64         `json:"records"`
	AchievedRPS  float64        `json:"achieved_rps"`
	Complete     bool           `json:"complete"`
	PerAgent     []AgentSummary `json:"per_agent"`
}

// Options control the writer.
type Options struct {
	Dir string
	// Pace writes at the configured rate with a token bucket; without it
	// the writer goes as fast as it can (tests, determinism checks).
	Pace bool
	// Clock is the monotonic origin for append_mono_ns. The latency
	// harness passes its own so paints and appends share one clock.
	Clock  time.Time
	Faults Faults
}

// LogName and LedgerName are the per-agent file names.
func LogName(a int) string    { return fmt.Sprintf("agent-%03d.log", a) }
func LedgerName(a int) string { return fmt.Sprintf("ledger-a%03d.jsonl", a) }

// Run writes every agent's log and ledger into opt.Dir. Each line goes to
// the file in one write call on an O_APPEND descriptor. Cancelling ctx
// stops the run; the ledger then holds exactly the records processed.
func Run(ctx context.Context, cfg Config, opt Options) (Summary, error) {
	if err := cfg.Normalize(); err != nil {
		return Summary{}, err
	}
	if err := os.MkdirAll(opt.Dir, 0o755); err != nil {
		return Summary{}, err
	}
	if opt.Clock.IsZero() {
		opt.Clock = time.Now()
	}
	sum := Summary{
		Seed: cfg.Seed, RunID: cfg.RunID, Agents: cfg.Agents, TargetRPS: cfg.RPS,
		Distribution: cfg.Distribution, Format: cfg.Format, Start: cfg.Start,
		Duration: cfg.Duration.String(), Paced: opt.Pace, PerAgent: make([]AgentSummary, cfg.Agents),
	}
	began := time.Now()
	var wg sync.WaitGroup
	errs := make([]error, cfg.Agents)
	for a := range cfg.Agents {
		wg.Go(func() {
			sum.PerAgent[a], errs[a] = runAgent(ctx, &cfg, opt, a)
		})
	}
	wg.Wait()
	elapsed := time.Since(began)
	sum.Elapsed = elapsed.String()
	sum.Complete = ctx.Err() == nil
	for _, s := range sum.PerAgent {
		sum.Records += s.Records
	}
	sum.AchievedRPS = float64(sum.Records) / elapsed.Seconds()
	for _, err := range errs {
		if err != nil {
			return sum, err
		}
	}
	data, err := json.MarshalIndent(sum, "", "  ")
	if err != nil {
		return sum, err
	}
	return sum, os.WriteFile(filepath.Join(opt.Dir, "run.json"), append(data, '\n'), 0o644)
}

func runAgent(ctx context.Context, cfg *Config, opt Options, a int) (s AgentSummary, err error) {
	s = AgentSummary{Agent: a, Rate: cfg.AgentRate(a)}
	name := LogName(a)
	f, err := os.OpenFile(filepath.Join(opt.Dir, name), os.O_CREATE|os.O_WRONLY|os.O_APPEND|os.O_TRUNC, 0o644)
	if err != nil {
		return s, err
	}
	defer func() {
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}()
	lf, err := os.Create(filepath.Join(opt.Dir, LedgerName(a)))
	if err != nil {
		return s, err
	}
	ledger := bufio.NewWriterSize(lf, 1<<18)
	enc := json.NewEncoder(ledger)
	defer func() {
		if ferr := ledger.Flush(); err == nil {
			err = ferr
		}
		if cerr := lf.Close(); err == nil {
			err = cerr
		}
	}()

	bucket := newTokenBucket(cfg.AgentRate(a))
	n := cfg.AgentRecords(a)
	buf := make([]byte, 0, 4096)
	var offset int64
	for seq := uint64(1); seq <= n; seq++ {
		if seq%256 == 0 && ctx.Err() != nil {
			break
		}
		if opt.Pace {
			if err := bucket.take(ctx); err != nil {
				break
			}
		}
		ev := cfg.Record(a, seq, buf)
		buf = ev.Line[:0]
		rec := LedgerRecord{
			Agent: a, Seq: seq, RequestID: ev.RequestID, EventTime: ev.EventTime, File: name,
			Offset: offset, Len: len(ev.Line), Kind: ev.Kind, Format: ev.Format,
			Service: ev.Service, Status: ev.Status, Bytes: ev.Bytes, Late: ev.Late, Appended: true,
		}
		s.Records++
		switch ev.Kind {
		case KindValid:
			s.Valid++
		case KindMarker:
			s.Markers++
		case KindInvalid:
			s.Invalid++
		}
		if ev.Late {
			s.Late++
		}
		switch {
		case opt.Faults.inGap(a, seq):
			rec.Appended, rec.SourceGap, rec.Offset, rec.Len = false, true, -1, 0
			s.SourceGap++
		case opt.Faults.has(opt.Faults.Drop, a, seq):
			// The ledger claims the append; the file never gets it.
			rec.Offset = -1
			s.Dropped++
		default:
			writes := 1
			if opt.Faults.has(opt.Faults.Dup, a, seq) {
				writes = 2
				s.Duplicated++
			}
			for range writes {
				if _, err := f.Write(ev.Line); err != nil {
					return s, err
				}
				offset += int64(len(ev.Line))
			}
		}
		rec.AppendMonoNS = time.Since(opt.Clock).Nanoseconds()
		if err := enc.Encode(&rec); err != nil {
			return s, err
		}
	}
	s.FileBytes = offset
	return s, nil
}

// tokenBucket paces one agent: tokens refill at rate per second up to a
// burst of 50 ms worth.
type tokenBucket struct {
	rate   float64
	burst  float64
	tokens float64
	last   time.Time
}

func newTokenBucket(rate float64) *tokenBucket {
	burst := max(1, rate/20)
	return &tokenBucket{rate: rate, burst: burst, tokens: 1, last: time.Now()}
}

func (b *tokenBucket) take(ctx context.Context) error {
	for {
		now := time.Now()
		b.tokens = min(b.burst, b.tokens+now.Sub(b.last).Seconds()*b.rate)
		b.last = now
		if b.tokens >= 1 {
			b.tokens--
			return nil
		}
		wait := time.Duration((1 - b.tokens) / b.rate * float64(time.Second))
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		case <-t.C:
		}
	}
}
