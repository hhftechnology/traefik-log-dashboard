package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hhftechnology/traefik-log-dashboard/tests/load/internal/gen"
)

// capture runs the command and returns what it printed.
func capture(t *testing.T, args ...string) (string, error) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	saved := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = saved }()
	printed := make(chan string)
	go func() {
		b, _ := io.ReadAll(r)
		printed <- string(b)
	}()
	runErr := run(args)
	_ = w.Close()
	return <-printed, runErr
}

func TestRunWritesLogsAndLedgers(t *testing.T) {
	dir := t.TempDir()
	out, err := capture(t, "-out", dir, "-no-pace", "-rps", "100", "-duration", "2s",
		"-drop", "0:3", "-dup", "1:4", "-gap", "0:10-12")
	if err != nil {
		t.Fatal(err)
	}
	var sum gen.Summary
	if err := json.Unmarshal([]byte(out), &sum); err != nil {
		t.Fatalf("the summary is not JSON: %v\n%s", err, out)
	}
	if !sum.Complete || sum.Records != 200 || len(sum.PerAgent) != 2 {
		t.Fatalf("summary %+v, want a complete run of 200 records over 2 agents", sum)
	}
	if files, _ := filepath.Glob(filepath.Join(dir, "ledger-a*.jsonl")); len(files) != 2 {
		t.Fatalf("ledgers %v, want one file per agent", files)
	}
	ledger, err := os.ReadFile(filepath.Join(dir, "ledger-a000.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(ledger), `"source_gap":true`); n != 3 {
		t.Fatalf("the ledger marks %d source gaps, want the 3 of -gap 0:10-12", n)
	}
}

func TestCalibrate(t *testing.T) {
	kept := t.TempDir()
	for _, tc := range []struct {
		name string
		args []string
		keep string
	}{
		{"temporary files", nil, ""},
		{"kept files", []string{"-keep", "-out", kept}, kept},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := capture(t, append([]string{"-calibrate", "-rps", "200", "-agents", "2", "-duration", "200ms"}, tc.args...)...)
			if err != nil {
				t.Fatal(err)
			}
			var got struct {
				Target  float64 `json:"target_rps"`
				Agents  int     `json:"agents"`
				Records int     `json:"records"`
				Bytes   int64   `json:"file_bytes"`
				Kept    string  `json:"files_kept_in"`
			}
			if err := json.Unmarshal([]byte(out), &got); err != nil {
				t.Fatalf("the report is not JSON: %v\n%s", err, out)
			}
			if got.Target != 200 || got.Agents != 2 || got.Records != 40 || got.Bytes == 0 || got.Kept != tc.keep {
				t.Fatalf("report %+v", got)
			}
		})
	}
	if files, _ := os.ReadDir(kept); len(files) == 0 {
		t.Fatal("-keep left no files")
	}
}

func TestRunRefusesBadArguments(t *testing.T) {
	notADir := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(notADir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"no output directory", nil, "-out is required"},
		{"start time", []string{"-start", "yesterday"}, "-start"},
		{"unknown flag", []string{"-nope"}, "not defined"},
		{"rate", []string{"-out", t.TempDir(), "-rps", "0"}, "rps must be positive"},
		{"calibration rate", []string{"-calibrate", "-rps", "-1"}, "rps must be positive"},
		{"calibration defaults meet a bad path", []string{"-calibrate", "-keep", "-out", filepath.Join(notADir, "x")}, "not a directory"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := capture(t, tc.args...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error containing %q", err, tc.want)
			}
		})
	}
}

func TestFaultFlags(t *testing.T) {
	var refs refList
	if err := refs.Set("2:7"); err != nil || len(refs) != 1 || refs[0] != (gen.SeqRef{Agent: 2, Seq: 7}) {
		t.Fatalf("refs %v, %v", refs, err)
	}
	if refs.String() != "[{2 7}]" {
		t.Fatalf("refs print as %s", refs.String())
	}
	for _, bad := range []string{"7", "x:7", "2:x"} {
		if err := refs.Set(bad); err == nil {
			t.Errorf("-drop %q was accepted", bad)
		}
	}
	var ranges rangeList
	if err := ranges.Set("1:5-9"); err != nil || len(ranges) != 1 || ranges[0] != (gen.SeqRange{Agent: 1, From: 5, To: 9}) {
		t.Fatalf("ranges %v, %v", ranges, err)
	}
	if ranges.String() != "[{1 5 9}]" {
		t.Fatalf("ranges print as %s", ranges.String())
	}
	for _, bad := range []string{"1:5", "x:5-9", "1:x-9", "1:5-x", "1:9-5"} {
		if err := ranges.Set(bad); err == nil {
			t.Errorf("-gap %q was accepted", bad)
		}
	}
}
