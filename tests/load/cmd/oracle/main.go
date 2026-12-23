// Command oracle reconciles a load run's ledgers with what the system under
// test reported, and prints the report as JSON. It exits 1 when the
// verdict is fail.
//
//	oracle -ledger DIR -observed observed.json [-row L01 -seed 42 -require-latency]
//
// observed.json is the system's side, written by the measurement harness
// from the system's API: per agent buckets, totals, the request ID archive
// when it is on, and marker paint times on the harness clock.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/hhftechnology/traefik-log-dashboard/tests/load/internal/oracle"
)

func main() {
	code, err := run(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "oracle:", err)
		os.Exit(2)
	}
	os.Exit(code)
}

func run(args []string) (int, error) {
	fs := flag.NewFlagSet("oracle", flag.ContinueOnError)
	dir := fs.String("ledger", "", "directory holding ledger-a*.jsonl")
	obsFile := fs.String("observed", "", "the system's results (JSON)")
	var opt oracle.Options
	fs.StringVar(&opt.Row, "row", "", "matrix row, for the report")
	fs.Uint64Var(&opt.Seed, "seed", 0, "generator seed, for the report")
	fs.BoolVar(&opt.RequireLatency, "require-latency", false, "fail when no marker paints were measured")
	fs.DurationVar(&opt.P95Limit, "p95", 0, "p95 source-to-paint limit (default 2s)")
	fs.DurationVar(&opt.P99Limit, "p99", 0, "p99 source-to-paint limit (default 5s)")
	if err := fs.Parse(args); err != nil {
		return 0, err
	}
	if *dir == "" || *obsFile == "" {
		return 0, errors.New("-ledger and -observed are required")
	}
	files, err := filepath.Glob(filepath.Join(*dir, "ledger-a*.jsonl"))
	if err != nil {
		return 0, err
	}
	if len(files) == 0 {
		return 0, fmt.Errorf("no ledger files in %s", *dir)
	}
	sort.Strings(files)
	var ledger []oracle.Record
	for _, name := range files {
		recs, err := readLedger(name)
		if err != nil {
			return 0, err
		}
		ledger = append(ledger, recs...)
	}
	data, err := os.ReadFile(*obsFile)
	if err != nil {
		return 0, err
	}
	var obs oracle.Observed
	if err := json.Unmarshal(data, &obs); err != nil {
		return 0, fmt.Errorf("%s: %w", *obsFile, err)
	}
	rep, err := oracle.Check(ledger, obs, opt)
	if err != nil {
		return 0, err
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(rep); err != nil {
		return 0, err
	}
	if rep.Verdict != oracle.VerdictPass {
		return 1, nil
	}
	return 0, nil
}

func readLedger(name string) ([]oracle.Record, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	recs, err := oracle.ReadLedger(json.NewDecoder(f))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return recs, nil
}
