package logs

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// Benchmarks for the parser, the line reader, the follower and the
// historical tail. Lines come from the committed Traefik fixtures
// (testdata/traefik/<tag>/): the real files written by gen.sh when they are
// present, the synthetic files otherwise. Run with
//
//	go test -run='^$' -bench=. -benchmem -count=10 ./pkg/logs/
//
// and compare runs with benchstat on the same host only.

// benchMaxLine keeps the long-line fixtures out of the parse corpus: they
// test limits, not typical traffic.
const benchMaxLine = 8 << 10

type benchCorpus struct {
	byFormat map[Format][]string
	source   string // "real" or "synthetic"
}

var (
	benchCorpusOnce sync.Once
	benchCorpusData benchCorpus
)

// loadBenchCorpus groups the fixture access lines by format. It prefers the
// real fixture files and falls back to the synthetic ones while the real
// files have not been generated.
func loadBenchCorpus(tb testing.TB) benchCorpus {
	tb.Helper()
	benchCorpusOnce.Do(func() {
		files := fixtureDataFiles(tb)
		var real []string
		for _, rel := range files {
			if slices.Contains(realFixtureFiles, rel) {
				real = append(real, rel)
			}
		}
		source := "synthetic"
		if len(real) > 0 {
			files, source = real, "real"
		}
		c := benchCorpus{byFormat: map[Format][]string{}, source: source}
		for _, rel := range files {
			_, content := fixtureContent(tb, rel)
			for _, line := range splitFixtureLines(content) {
				if len(line) > benchMaxLine {
					continue
				}
				rec, err := ParseRecord(line)
				if err != nil || rec == nil || rec.Kind != KindAccess {
					continue
				}
				c.byFormat[rec.Format] = append(c.byFormat[rec.Format], line)
			}
		}
		// The synthetic fixtures have no genericCLF file: cut the common
		// lines after their user agent, which is the genericCLF layout.
		if len(c.byFormat[FormatGenericCLF]) == 0 {
			for _, line := range c.byFormat[FormatCommon] {
				g := genericFromCommon(line)
				if rec, err := ParseRecord(g); err == nil && rec != nil && rec.Format == FormatGenericCLF {
					c.byFormat[FormatGenericCLF] = append(c.byFormat[FormatGenericCLF], g)
				}
			}
		}
		benchCorpusData = c
	})
	return benchCorpusData
}

// genericFromCommon returns a common-format line up to the end of its sixth
// unescaped quote (request, referer, user agent), or "" when it has fewer.
func genericFromCommon(line string) string {
	quotes := 0
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case '\\':
			i++
		case '"':
			quotes++
			if quotes == 6 {
				return line[:i+1]
			}
		}
	}
	return ""
}

func benchLines(b *testing.B, f Format) []string {
	b.Helper()
	c := loadBenchCorpus(b)
	lines := c.byFormat[f]
	if len(lines) == 0 {
		b.Fatalf("no %s lines in the %s fixtures", f, c.source)
	}
	b.Logf("%d %s lines from the %s fixtures", len(lines), f, c.source)
	return lines
}

func benchmarkParseFormat(b *testing.B, f Format) {
	lines := benchLines(b, f)
	total := 0
	for _, l := range lines {
		total += len(l)
	}
	b.ReportAllocs()
	b.SetBytes(int64(total / len(lines)))
	i := 0
	for b.Loop() {
		if _, err := ParseRecord(lines[i]); err != nil {
			b.Fatal(err)
		}
		i++
		if i == len(lines) {
			i = 0
		}
	}
	b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "lines/s")
}

func BenchmarkParseJSON(b *testing.B)       { benchmarkParseFormat(b, FormatJSON) }
func BenchmarkParseCommonCLF(b *testing.B)  { benchmarkParseFormat(b, FormatCommon) }
func BenchmarkParseGenericCLF(b *testing.B) { benchmarkParseFormat(b, FormatGenericCLF) }

// benchFollowLines is the size of the file the reader and follower
// benchmarks read in each iteration.
const benchFollowLines = 20000

// benchJSONFile returns benchFollowLines JSON fixture lines, repeated as
// needed, each ending in "\n".
func benchJSONFile(b *testing.B) []byte {
	b.Helper()
	lines := benchLines(b, FormatJSON)
	var buf bytes.Buffer
	for i := range benchFollowLines {
		buf.WriteString(lines[i%len(lines)])
		buf.WriteByte('\n')
	}
	return buf.Bytes()
}

// BenchmarkLineReader reads complete lines from memory, without parsing.
func BenchmarkLineReader(b *testing.B) {
	data := benchJSONFile(b)
	b.ReportAllocs()
	b.SetBytes(int64(len(data)))
	for b.Loop() {
		lr := NewLineReader(bytes.NewReader(data), 0, 0)
		n := 0
		for {
			_, err := lr.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				b.Fatal(err)
			}
			n++
		}
		if n != benchFollowLines {
			b.Fatalf("read %d lines, want %d", n, benchFollowLines)
		}
	}
	b.ReportMetric(float64(b.N*benchFollowLines)/b.Elapsed().Seconds(), "lines/s")
}

var errBenchDone = errors.New("benchmark file read")

// BenchmarkFollowThroughput follows a file of JSON fixture lines from its
// start and parses every line, as the agent's ingest does. Its lines/s at
// GOMAXPROCS=1 is the single-core headroom figure for the release gates.
func BenchmarkFollowThroughput(b *testing.B) {
	data := benchJSONFile(b)
	path := filepath.Join(b.TempDir(), "access.log")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.SetBytes(int64(len(data)))
	for b.Loop() {
		n := 0
		fl := NewFollower(FollowOptions{Paths: []string{path}, PollInterval: time.Millisecond})
		err := fl.Run(context.Background(), func(batch FollowBatch) error {
			if batch.Gap != nil {
				return errors.New("unexpected gap")
			}
			for _, l := range batch.Lines {
				if _, err := ParseRecord(l.Text); err != nil {
					return err
				}
			}
			n += len(batch.Lines)
			if n >= benchFollowLines {
				return errBenchDone
			}
			return nil
		})
		if !errors.Is(err, errBenchDone) {
			b.Fatalf("follower stopped after %d lines: %v", n, err)
		}
	}
	b.ReportMetric(float64(b.N*benchFollowLines)/b.Elapsed().Seconds(), "lines/s")
}

const (
	benchTailRecords = DefaultHistoryTailRecords // 5,000
	benchTailFile    = 1 << 30                   // 1 GiB, sparse
)

// BenchmarkTailHistory5000 plans and reads the last 5,000 records of a
// 1 GiB sparse file and parses them, as the stream does when it attaches.
func BenchmarkTailHistory5000(b *testing.B) {
	lines := benchLines(b, FormatJSON)
	var tail strings.Builder
	for i := range benchTailRecords + 1000 {
		tail.WriteString(lines[i%len(lines)])
		tail.WriteByte('\n')
	}
	path := filepath.Join(b.TempDir(), "access.log")
	f, err := os.Create(path)
	if err != nil {
		b.Fatal(err)
	}
	if err := f.Truncate(benchTailFile); err != nil {
		_ = f.Close()
		b.Fatal(err)
	}
	if _, err := f.WriteAt([]byte(tail.String()), benchTailFile-int64(tail.Len())); err != nil {
		_ = f.Close()
		b.Fatal(err)
	}
	if err := f.Close(); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		w, err := PlanTail(path, benchTailRecords, 0)
		if err != nil {
			b.Fatal(err)
		}
		n := 0
		err = w.Each(func(l Line) error {
			if _, err := ParseRecord(l.Text); err != nil {
				return err
			}
			n++
			return nil
		})
		_ = w.Close()
		if err != nil {
			b.Fatal(err)
		}
		if n != benchTailRecords {
			b.Fatalf("read %d records, want %d", n, benchTailRecords)
		}
	}
	b.ReportMetric(float64(b.N*benchTailRecords)/b.Elapsed().Seconds(), "records/s")
}
