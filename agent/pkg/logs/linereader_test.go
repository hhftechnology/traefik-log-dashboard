package logs

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"unicode/utf8"
)

// readAll returns every complete line and the committed offset.
func readAll(t *testing.T, r io.Reader, offset int64, max int) ([]Line, *LineReader) {
	t.Helper()
	lr := NewLineReader(r, offset, max)
	var lines []Line
	for {
		line, err := lr.Next()
		if errors.Is(err, io.EOF) {
			return lines, lr
		}
		if err != nil {
			t.Fatalf("Next: %v", err)
		}
		lines = append(lines, line)
	}
}

func TestLineReaderBoundaries(t *testing.T) {
	const max = DefaultMaxLineBytes
	for _, n := range []int{8191, 8192, 8193, max - 1, max, max + 1, 1 << 20} {
		long := strings.Repeat("a", n)
		input := "first\n" + long + "\nlast\n"
		for _, name := range []string{"whole", "one-byte"} {
			var r io.Reader = strings.NewReader(input)
			if name == "one-byte" {
				r = iotest.OneByteReader(r)
			}
			lines, lr := readAll(t, r, 0, max)
			want := []string{"first", long, "last"}
			if n > max {
				want = []string{"first", "last"}
				if lr.Oversized != 1 {
					t.Errorf("%d bytes (%s): oversized = %d, want 1", n, name, lr.Oversized)
				}
			}
			if len(lines) != len(want) {
				t.Fatalf("%d bytes (%s): got %d lines, want %d", n, name, len(lines), len(want))
			}
			for i, l := range lines {
				if l.Text != want[i] {
					t.Errorf("%d bytes (%s): line %d has %d bytes, want %d", n, name, i, len(l.Text), len(want[i]))
				}
			}
			if lr.Committed() != int64(len(input)) {
				t.Errorf("%d bytes (%s): committed %d, want %d", n, name, lr.Committed(), len(input))
			}
			last := lines[len(lines)-1]
			if last.Offset != int64(len(input)-len("last\n")) {
				t.Errorf("%d bytes (%s): last line offset %d", n, name, last.Offset)
			}
		}
	}
}

func TestLineReaderFixtureLengths(t *testing.T) {
	for _, name := range []string{"long-8191.log", "long-8192.log", "long-8193.log", "long-65536.log"} {
		content, err := os.ReadFile(filepath.Join(fixtureDir(), "synthetic", name))
		if err != nil {
			t.Fatal(err)
		}
		lines, lr := readAll(t, bytes.NewReader(content), 0, 0)
		if len(lines) != 1 || lr.Oversized != 0 {
			t.Fatalf("%s: %d lines, %d oversized", name, len(lines), lr.Oversized)
		}
		if lines[0].Length != int64(len(content)) || lr.Committed() != int64(len(content)) {
			t.Fatalf("%s: length %d, committed %d, file %d", name, lines[0].Length, lr.Committed(), len(content))
		}
		if rec, err := ParseRecord(lines[0].Text); err != nil || rec == nil {
			t.Fatalf("%s: does not parse: %v", name, err)
		}
	}
}

func TestPartialTrailingLineNotConsumed(t *testing.T) {
	content, err := os.ReadFile(filepath.Join(fixtureDir(), "synthetic", "partial-tail.log"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.HasSuffix(content, []byte("\n")) {
		t.Fatal("partial-tail.log should end without a newline")
	}
	cut := bytes.LastIndexByte(content, '\n') + 1

	lines, lr := readAll(t, bytes.NewReader(content), 0, 0)
	if lr.Committed() != int64(cut) {
		t.Fatalf("committed %d, want %d (start of the partial line)", lr.Committed(), cut)
	}
	for _, l := range lines {
		if l.Offset+l.Length > int64(cut) {
			t.Fatalf("a line reaches into the partial tail: %+v", l)
		}
	}

	// Once the line is completed, reading from the committed offset returns it whole.
	completed := append(append([]byte{}, content...), '\n')
	rest, lr2 := readAll(t, bytes.NewReader(completed[cut:]), int64(cut), 0)
	if len(rest) != 1 || rest[0].Offset != int64(cut) || rest[0].Text != string(content[cut:]) {
		t.Fatalf("completed tail read as %+v", rest)
	}
	if lr2.Committed() != int64(len(completed)) {
		t.Fatalf("committed %d after the tail, want %d", lr2.Committed(), len(completed))
	}

	// An over-long partial line is not consumed either.
	long := "ok\n" + strings.Repeat("b", 100)
	_, lr3 := readAll(t, strings.NewReader(long), 0, 10)
	if lr3.Committed() != 3 {
		t.Fatalf("over-long partial line consumed: committed %d", lr3.Committed())
	}
}

func TestCRLFAndInvalidUTF8(t *testing.T) {
	content, err := os.ReadFile(filepath.Join(fixtureDir(), "synthetic", "crlf.log"))
	if err != nil {
		t.Fatal(err)
	}
	lines, lr := readAll(t, bytes.NewReader(content), 0, 0)
	if len(lines) == 0 || lr.Committed() != int64(len(content)) {
		t.Fatalf("crlf.log: %d lines, committed %d of %d", len(lines), lr.Committed(), len(content))
	}
	for _, l := range lines {
		if strings.HasSuffix(l.Text, "\r") {
			t.Fatalf("line at %d keeps its \\r", l.Offset)
		}
		if bytes.HasSuffix(content[l.Offset:l.Offset+l.Length], []byte("\r\n")) && l.Length != int64(len(l.Text)+2) {
			t.Fatalf("line at %d: length %d does not count \\r\\n", l.Offset, l.Length)
		}
		if rec, err := ParseRecord(l.Text); err != nil || rec == nil {
			t.Fatalf("crlf.log line at %d does not parse: %v", l.Offset, err)
		}
	}

	content, err = os.ReadFile(filepath.Join(fixtureDir(), "synthetic", "invalid-utf8.log"))
	if err != nil {
		t.Fatal(err)
	}
	lines, _ = readAll(t, bytes.NewReader(content), 0, 0)
	var sawInvalid bool
	for _, l := range lines {
		if !utf8.ValidString(l.Text) {
			sawInvalid = true
			// The bytes reach the parser as they are.
			if !bytes.Contains(content, []byte(l.Text)) {
				t.Fatal("invalid UTF-8 bytes were changed")
			}
		}
		if _, err := ParseRecord(l.Text); err != nil && !strings.HasPrefix(l.Text, "{") {
			t.Fatalf("invalid-utf8.log line at %d: %v", l.Offset, err)
		}
	}
	if !sawInvalid {
		t.Fatal("invalid-utf8.log has no invalid UTF-8 line")
	}
}

func TestLineReaderOffsetsExact(t *testing.T) {
	input := "a\r\n\nbb\nccc\r\n" + strings.Repeat("x", 20) + "\nd"
	lines, lr := readAll(t, iotest.HalfReader(strings.NewReader(input)), 100, 10)
	want := []Line{
		{Text: "a", Offset: 100, Length: 3},
		{Text: "", Offset: 103, Length: 1},
		{Text: "bb", Offset: 104, Length: 3},
		{Text: "ccc", Offset: 107, Length: 5},
	}
	if len(lines) != len(want) {
		t.Fatalf("got %+v", lines)
	}
	for i := range want {
		if lines[i] != want[i] {
			t.Errorf("line %d = %+v, want %+v", i, lines[i], want[i])
		}
	}
	if lr.Oversized != 1 {
		t.Errorf("oversized = %d, want 1", lr.Oversized)
	}
	if got, wantPos := lr.Committed(), int64(100+len(input)-1); got != wantPos {
		t.Errorf("committed %d, want %d", got, wantPos)
	}
	// Each returned line is exactly the bytes at its offset.
	for _, l := range lines {
		raw := input[l.Offset-100 : l.Offset-100+l.Length]
		if strings.TrimRight(raw, "\r\n") != l.Text {
			t.Errorf("bytes at %d are %q, line says %q", l.Offset, raw, l.Text)
		}
	}
}

func TestLineReaderReadError(t *testing.T) {
	boom := errors.New("boom")
	lr := NewLineReader(io.MultiReader(strings.NewReader("one\ntwo"), iotest.ErrReader(boom)), 0, 0)
	if l, err := lr.Next(); err != nil || l.Text != "one" {
		t.Fatalf("first line: %+v %v", l, err)
	}
	if _, err := lr.Next(); !errors.Is(err, boom) {
		t.Fatalf("want read error, got %v", err)
	}
	if lr.Committed() != 4 {
		t.Fatalf("committed %d, want 4", lr.Committed())
	}
}

func TestStreamFromPositionKeepsPartialLine(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "access.log")
	full := `192.0.2.10 - - [14/Dec/2026:10:00:01 +0000] "GET /a HTTP/1.1" 200 17 "-" "-" 1 "r@file" "http://192.0.2.20:80" 1ms` + "\n"
	partial := `192.0.2.10 - - [14/Dec/2026:10:00:02 +0000] "GET /b HTTP/1.1" 200 17`
	if err := os.WriteFile(path, []byte(full+partial), 0o600); err != nil {
		t.Fatal(err)
	}
	logs, pos, err := StreamFromPosition(t.Context(), path, 0, 10, 0)
	if err != nil || len(logs) != 1 || pos != int64(len(full)) {
		t.Fatalf("got %d logs, pos %d, err %v", len(logs), pos, err)
	}
	res, err := GetLog(path, 0)
	if err != nil || len(res.Logs) != 1 || res.Positions[0].Position != int64(len(full)) {
		t.Fatalf("GetLog: %d logs, pos %+v, err %v", len(res.Logs), res.Positions, err)
	}

	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(` "-" "-" 2 "r@file" "http://192.0.2.20:80" 1ms` + "\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	logs, pos2, err := StreamFromPosition(t.Context(), path, pos, 10, 0)
	if err != nil || len(logs) != 1 || logs[0].RequestPath != "/b" {
		t.Fatalf("completed line: %d logs, err %v", len(logs), err)
	}
	if info, _ := os.Stat(path); pos2 != info.Size() {
		t.Fatalf("pos %d, size %d", pos2, info.Size())
	}

	// A batch limit stops before the next line, at its exact start.
	logs, pos3, err := StreamFromPosition(t.Context(), path, 0, 1, 0)
	if err != nil || len(logs) != 1 || pos3 != int64(len(full)) {
		t.Fatalf("batch of 1: %d logs, pos %d, err %v", len(logs), pos3, err)
	}
}
