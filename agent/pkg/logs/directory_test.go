package logs

import (
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// logDir builds a log directory: two access logs, an error log, a gzip
// archive, a file that is no log and a subdirectory.
func logDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("access-1.log", testLogLines[0]+"\n")
	write("access-2.log", testLogLines[1]+"\n"+testLogLines[2]+"\n")
	write("error.log", `{"level":"error","time":"2024-01-01T00:00:00Z","message":"boom"}`+"\n")
	write("notes.txt", "not a log\n")
	if err := os.Mkdir(filepath.Join(dir, "a-directory.log"), 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, "access-0.log.gz")) //nolint:gosec // test temp dir
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	if _, err := gz.Write([]byte(testLogLines[0] + "\n" + testLogLines[1] + "\n")); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return dir
}

func paths(r LogResult) []string {
	var out []string
	for _, l := range r.Logs {
		out = append(out, l.RequestPath)
	}
	return out
}

// Without positions a directory answers with the tail of its newest log.
func TestDirectoryTail(t *testing.T) {
	got, err := GetLogsWithLimit(logDir(t), nil, false, false, 10)
	if err != nil {
		t.Fatal(err)
	}
	if p := paths(got); len(p) != 2 || p[0] != "/login" || p[1] != "/api" {
		t.Errorf("tail holds %v, want /login and /api of access-2.log", p)
	}
}

// With positions each matching file is read on from its own position.
func TestDirectoryPositions(t *testing.T) {
	dir := logDir(t)
	first := int64(len(testLogLines[1]) + 1)
	for _, tc := range []struct {
		name       string
		compressed bool
		logs       int
		files      int
	}{{"plain files", false, 2, 3}, {"with archives", true, 4, 4}} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := GetLogsWithLimit(dir, []Position{{Filename: "access-2.log", Position: first}}, false, tc.compressed, 0)
			if err != nil {
				t.Fatal(err)
			}
			if len(got.Logs) != tc.logs {
				t.Errorf("read %v, want %d records", paths(got), tc.logs)
			}
			// a-directory.log is a directory: it can't be read and has no position.
			if len(got.Positions) != tc.files-1 {
				t.Errorf("positions %+v, want one per readable file (%d)", got.Positions, tc.files-1)
			}
			for _, p := range got.Positions {
				if p.Filename == "access-2.log" && p.Position != first+int64(len(testLogLines[2])+1) {
					t.Errorf("access-2.log stands at %d", p.Position)
				}
			}
		})
	}
}

func TestDirectoryWithoutMatchingLogs(t *testing.T) {
	got, err := GetDirectoryLogs(t.TempDir(), nil, true, false)
	if err != nil || got.Logs == nil || len(got.Logs) != 0 || got.Positions == nil {
		t.Errorf("an empty directory gave %+v, %v; want empty lists", got, err)
	}
	if _, err := GetDirectoryLogs(filepath.Join(t.TempDir(), "none"), nil, false, false); err == nil {
		t.Error("a missing directory gave no error")
	}
}

func TestRecentLogs(t *testing.T) {
	dir := logDir(t)
	since := time.Date(2024, 1, 1, 0, 0, 2, 0, time.UTC)
	got, err := GetRecentLogs(filepath.Join(dir, "access-2.log"), since)
	if err != nil {
		t.Fatal(err)
	}
	if p := paths(got); len(p) != 1 || p[0] != "/api" {
		t.Errorf("since %s: %v, want /api", since, p)
	}

	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(filepath.Join(dir, "access-1.log"), old, old); err != nil {
		t.Fatal(err)
	}
	got, err = GetRecentLogs(dir, time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range paths(got) {
		if p == "/" {
			t.Error("a file last written before the limit was read")
		}
	}
	for _, missing := range []func() (LogResult, error){
		func() (LogResult, error) { return GetRecentLogs(filepath.Join(dir, "none"), since) },
		func() (LogResult, error) { return GetRecentDirectoryLogs(filepath.Join(dir, "none"), since) },
	} {
		if _, err := missing(); err == nil {
			t.Error("a missing path gave no error")
		}
	}
}

func TestCompressedLog(t *testing.T) {
	dir := logDir(t)
	got, err := GetLog(filepath.Join(dir, "access-0.log.gz"), 0)
	if err != nil || len(got.Logs) != 2 {
		t.Fatalf("read %v, %v; want 2 records", paths(got), err)
	}
	fake := filepath.Join(dir, "fake.gz")
	if err := os.WriteFile(fake, []byte("plain text"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := GetLog(fake, 0); err == nil {
		t.Error("a file that is not gzip gave no error")
	}
	if _, err := GetLog(filepath.Join(dir, "none.log"), 0); err == nil {
		t.Error("a missing file gave no error")
	}
}

func TestLogSizes(t *testing.T) {
	dir := logDir(t)
	got, err := GetLogSizes(dir)
	if err != nil {
		t.Fatal(err)
	}
	s := got.Summary
	if len(got.Files) != 5 || s.TotalFiles != 5 || s.LogFilesCount != 3 || s.CompressedFilesCount != 1 {
		t.Errorf("directory: %+v", got)
	}
	if s.TotalSize != s.LogFilesSize+s.CompressedFilesSize+int64(len("not a log\n")) {
		t.Errorf("the sizes do not add up: %+v", s)
	}
	gz, err := GetLogSizes(filepath.Join(dir, "access-0.log.gz"))
	if err != nil || gz.Summary.CompressedFilesCount != 1 || gz.Summary.LogFilesCount != 0 {
		t.Errorf("one archive: %+v, %v", gz, err)
	}
	if _, err := GetLogSizes(filepath.Join(dir, "none")); err == nil {
		t.Error("a missing path gave no error")
	}
}
