package logs

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func scanAll(t *testing.T, data string, end int64, maxLine int, stopAfter int) ([]string, []int64, int64) {
	t.Helper()
	var lines []string
	var starts []int64
	r := bytes.NewReader([]byte(data))
	resume, err := ScanBackward(r, end, maxLine, func(line []byte, start int64) bool {
		if stopAfter >= 0 && len(lines) == stopAfter {
			return false
		}
		lines = append(lines, string(line))
		starts = append(starts, start)
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	return lines, starts, resume
}

func TestScanBackwardOrderAndResume(t *testing.T) {
	data := "one\n\ntwo\r\nthree\n"
	lines, starts, resume := scanAll(t, data, int64(len(data)), 0, -1)
	if strings.Join(lines, ",") != "three,two,one" || resume != 0 {
		t.Fatalf("lines %q resume %d", lines, resume)
	}
	if fmt.Sprint(starts) != "[10 5 0]" {
		t.Fatalf("starts %v", starts)
	}
	// Stop after one line: resume is just past "two", so a second scan
	// starts with it.
	lines, _, resume = scanAll(t, data, int64(len(data)), 0, 1)
	if len(lines) != 1 || resume != 10 {
		t.Fatalf("lines %q resume %d", lines, resume)
	}
	lines, _, resume = scanAll(t, data, resume, 0, -1)
	if strings.Join(lines, ",") != "two,one" || resume != 0 {
		t.Fatalf("second scan %q resume %d", lines, resume)
	}
}

func TestScanBackwardSkipsLongLinesAcrossChunks(t *testing.T) {
	var b strings.Builder
	var want []string
	for i := range 3000 {
		line := fmt.Sprintf("line-%04d-%s", i, strings.Repeat("x", i%97))
		b.WriteString(line + "\n")
		want = append([]string{line}, want...)
	}
	b.WriteString(strings.Repeat("y", 300) + "\n") // over the limit below
	b.WriteString("last\n")
	want = append([]string{"last"}, want...)
	data := b.String()
	lines, _, resume := scanAll(t, data, int64(len(data)), 200, -1)
	if resume != 0 || len(lines) != len(want) {
		t.Fatalf("got %d lines, want %d (resume %d)", len(lines), len(want), resume)
	}
	for i := range want {
		if lines[i] != want[i] {
			t.Fatalf("line %d = %q, want %q", i, lines[i], want[i])
		}
	}
}

func TestScanBackwardEmpty(t *testing.T) {
	lines, _, resume := scanAll(t, "", 0, 0, -1)
	if len(lines) != 0 || resume != 0 {
		t.Fatal(lines, resume)
	}
}
