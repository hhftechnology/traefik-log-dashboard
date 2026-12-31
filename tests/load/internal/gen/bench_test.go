package gen

import (
	"context"
	"testing"
	"time"
)

func benchRecord(b *testing.B, format string) {
	cfg := Config{Seed: 42, Agents: 50, RPS: 10000, Duration: time.Hour,
		Format: format, LatePermille: 5, InvalidPermille: 2, SlowPermille: 10}
	if err := cfg.Normalize(); err != nil {
		b.Fatal(err)
	}
	buf := make([]byte, 0, 4096)
	var n int64
	seq := uint64(0)
	for b.Loop() {
		seq++
		ev := cfg.Record(int(seq%50), seq, buf)
		buf = ev.Line[:0]
		n += int64(len(ev.Line))
	}
	b.SetBytes(n / int64(max(b.N, 1)))
}

func BenchmarkRecordJSON(b *testing.B) { benchRecord(b, FormatJSON) }
func BenchmarkRecordCLF(b *testing.B)  { benchRecord(b, FormatCLF) }

// BenchmarkRunUnpaced writes files and ledgers as fast as the disk allows.
func BenchmarkRunUnpaced(b *testing.B) {
	for b.Loop() {
		cfg := Config{Seed: 42, Agents: 4, RPS: 40000, Duration: time.Second}
		if _, err := Run(context.Background(), cfg, Options{Dir: b.TempDir()}); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(40000, "records/op")
}
