package traefik

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeLog(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "log")
	if err := os.WriteFile(p, []byte(content), 0o400); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestTailLines(t *testing.T) {
	for _, tc := range []struct {
		name, content string
		max           int
		want          []string
	}{
		{"empty", "", 5, nil},
		{"fewer than max", "a\nb\n", 5, []string{"a", "b"}},
		{"last max", "a\nb\nc\nd\n", 2, []string{"c", "d"}},
		{"partial last line left out", "a\nb\nhalf", 5, []string{"a", "b"}},
		{"blank and CRLF lines", "a\r\n\n  \nb\n", 5, []string{"a", "b"}},
		{"no newline at all", "only", 5, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tailLines(writeLog(t, tc.content), tc.max)
			if err != nil {
				t.Fatal(err)
			}
			if fmt.Sprint(got) != fmt.Sprint(tc.want) {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// TestTailLinesAcrossChunks: a file larger than one read chunk gives the
// last lines whole, and never a cut first line.
func TestTailLinesAcrossChunks(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 20000; i++ {
		fmt.Fprintf(&b, "line-%05d %s\n", i, strings.Repeat("x", 40))
	}
	p := writeLog(t, b.String())
	for _, max := range []int{1, 1000, 5000, 20000, 30000} {
		got, err := tailLines(p, max)
		if err != nil {
			t.Fatal(err)
		}
		want := min(max, 20000)
		if len(got) != want || !strings.HasPrefix(got[len(got)-1], "line-19999 ") || !strings.HasPrefix(got[0], fmt.Sprintf("line-%05d ", 20000-want)) {
			t.Errorf("max %d: %d lines, first %.12q last %.12q", max, len(got), got[0], got[len(got)-1])
		}
	}
}

func TestTailLinesErrors(t *testing.T) {
	if _, err := tailLines(filepath.Join(t.TempDir(), "missing"), 5); err == nil {
		t.Error("no error for a missing file")
	}
	if _, err := tailLines(t.TempDir(), 5); err == nil {
		t.Error("no error for a directory")
	}
}

func TestReadAccessLog(t *testing.T) {
	content := `{"DownstreamStatus":200,"Duration":5000000,"RequestPath":"/json","StartUTC":"2026-01-15T12:00:00Z"}
{"RequestPath":"/no-values","StartUTC":"2026-01-15T12:00:01Z"}
not a log line
192.0.2.1 - - [15/Jan/2026:12:00:02 +0000] "GET /clf HTTP/1.1" 404 10 "-" "agent" 1 "rt@docker" "http://10.0.0.1:80" 7ms
`
	got, err := ReadAccessLog(writeLog(t, content), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d records, want 3: %+v", len(got), got)
	}
	if got[0].RequestPath != "/json" || got[0].StatusMissing || got[0].DurationMissing {
		t.Errorf("JSON record %+v", got[0])
	}
	if !got[1].StatusMissing || !got[1].DurationMissing {
		t.Errorf("record with no values not marked: %+v", got[1])
	}
	if got[2].RequestPath != "/clf" || got[2].DownstreamStatus != 404 || got[2].Duration != 7_000_000 {
		t.Errorf("CLF record %+v", got[2])
	}
}

func TestReadErrorLog(t *testing.T) {
	content := `{"level":"error","time":"2026-01-15T12:00:00Z","message":"boom"}
{"level":"warn","time":"2026-01-15T12:00:01Z","msg":"short form"}
2026-01-15T12:00:02Z ERR text line
2026-01-15T12:00:03Z INF started
odd
`
	got, err := ReadErrorLog(writeLog(t, content), 10)
	if err != nil {
		t.Fatal(err)
	}
	want := []struct{ level, msg string }{{"error", "boom"}, {"warn", "short form"}, {"error", "text line"}, {"info", "started"}, {"unknown", "odd"}}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i, w := range want {
		if got[i].Level != w.level || got[i].Message != w.msg {
			t.Errorf("record %d = %+v, want %s %q", i, got[i], w.level, w.msg)
		}
	}
}
