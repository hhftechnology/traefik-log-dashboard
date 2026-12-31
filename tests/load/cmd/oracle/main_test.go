package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hhftechnology/traefik-log-dashboard/tests/load/internal/oracle"
)

func capture(t *testing.T, args ...string) (string, int, error) {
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
	code, runErr := run(args)
	_ = w.Close()
	return <-printed, code, runErr
}

func write(t *testing.T, name, body string) string {
	t.Helper()
	if err := os.WriteFile(name, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return name
}

func TestExitCodeFollowsTheVerdict(t *testing.T) {
	dir := t.TempDir()
	for a := range 2 {
		write(t, filepath.Join(dir, fmt.Sprintf("ledger-a%03d.jsonl", a)), fmt.Sprintf(
			`{"agent":%d,"seq":1,"request_id":"r-%d","event_time":"2026-01-01T00:00:01Z","kind":"valid","service":"svc@file","status":200,"bytes":10,"appended":true}`+"\n", a, a))
	}
	observed := func(name string, second int) string {
		return write(t, filepath.Join(dir, name), fmt.Sprintf(`{"bucket_seconds":5,"agents":[
			{"agent":0,"buckets":[{"start":"2026-01-01T00:00:00Z","count":1,"state":"complete"}]},
			{"agent":1,"buckets":[{"start":"2026-01-01T00:00:00Z","count":%d,"state":"complete"}]}]}`, second))
	}
	for _, tc := range []struct {
		name, file, verdict string
		code                int
		missing             int64
	}{
		{"every record shown", observed("good.json", 1), oracle.VerdictPass, 0, 0},
		{"one record lost", observed("lost.json", 0), oracle.VerdictFail, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, code, err := capture(t, "-ledger", dir, "-observed", tc.file, "-row", "L01", "-seed", "42")
			if err != nil {
				t.Fatal(err)
			}
			var rep oracle.Report
			if err := json.Unmarshal([]byte(out), &rep); err != nil {
				t.Fatalf("the report is not JSON: %v\n%s", err, out)
			}
			if code != tc.code || rep.Verdict != tc.verdict || rep.Missing != tc.missing {
				t.Fatalf("exit %d, verdict %s, missing %d; want %d, %s, %d", code, rep.Verdict, rep.Missing, tc.code, tc.verdict, tc.missing)
			}
			if rep.Row != "L01" || rep.Seed != 42 || rep.Expected != 2 {
				t.Fatalf("report %+v", rep)
			}
		})
	}
}

func TestRunRefusesBadInput(t *testing.T) {
	good, broken, empty := t.TempDir(), t.TempDir(), t.TempDir()
	write(t, filepath.Join(good, "ledger-a000.jsonl"), `{"agent":0,"seq":1,"request_id":"r","event_time":"2026-01-01T00:00:01Z","kind":"valid","appended":true}`)
	write(t, filepath.Join(broken, "ledger-a000.jsonl"), `{"agent":`)
	notJSON := write(t, filepath.Join(good, "bad.json"), "nope")
	noBucket := write(t, filepath.Join(good, "nobucket.json"), "{}")
	if err := os.Mkdir(filepath.Join(empty, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"no flags", nil, "-ledger and -observed are required"},
		{"unknown flag", []string{"-nope"}, "not defined"},
		{"bad directory pattern", []string{"-ledger", "[", "-observed", notJSON}, "syntax error in pattern"},
		{"no ledgers", []string{"-ledger", empty, "-observed", notJSON}, "no ledger files"},
		{"broken ledger", []string{"-ledger", broken, "-observed", notJSON}, "ledger record 1"},
		{"no observed file", []string{"-ledger", good, "-observed", filepath.Join(empty, "none.json")}, "no such file"},
		{"observed is not json", []string{"-ledger", good, "-observed", notJSON}, "bad.json"},
		{"no bucket size", []string{"-ledger", good, "-observed", noBucket}, "bucket_seconds must be positive"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := capture(t, tc.args...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error containing %q", err, tc.want)
			}
		})
	}
}
