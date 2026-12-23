// Command loadgen writes deterministic, numbered Traefik access logs and a
// ledger per agent for load runs, or calibrates the generator alone.
//
//	loadgen -seed 42 -agents 2 -rps 100 -duration 60s -out DIR
//	loadgen -calibrate [-rps 20000 -agents 50 -duration 5m -out DIR]
//
// Fault flags (-drop, -dup, -gap) are for the oracle self-test and fault
// runs only.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/tests/load/internal/gen"
)

type refList []gen.SeqRef

func (l *refList) String() string { return fmt.Sprint(*l) }
func (l *refList) Set(s string) error {
	a, seq, ok := strings.Cut(s, ":")
	if !ok {
		return errors.New("want AGENT:SEQ")
	}
	ai, err := strconv.Atoi(a)
	if err != nil {
		return err
	}
	si, err := strconv.ParseUint(seq, 10, 64)
	if err != nil {
		return err
	}
	*l = append(*l, gen.SeqRef{Agent: ai, Seq: si})
	return nil
}

type rangeList []gen.SeqRange

func (l *rangeList) String() string { return fmt.Sprint(*l) }
func (l *rangeList) Set(s string) error {
	a, span, ok := strings.Cut(s, ":")
	from, to, ok2 := strings.Cut(span, "-")
	if !ok || !ok2 {
		return errors.New("want AGENT:FROM-TO")
	}
	ai, err := strconv.Atoi(a)
	if err != nil {
		return err
	}
	f, err := strconv.ParseUint(from, 10, 64)
	if err != nil {
		return err
	}
	t, err := strconv.ParseUint(to, 10, 64)
	if err != nil || t < f {
		return errors.New("want AGENT:FROM-TO with FROM <= TO")
	}
	*l = append(*l, gen.SeqRange{Agent: ai, From: f, To: t})
	return nil
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "loadgen:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("loadgen", flag.ContinueOnError)
	var cfg gen.Config
	var drop, dup refList
	var gap rangeList
	start := fs.String("start", gen.DefaultStart.Format(time.RFC3339), "event time of seq 0 (RFC 3339)")
	out := fs.String("out", "", "output directory (calibration: a temporary directory when empty)")
	noPace := fs.Bool("no-pace", false, "write as fast as possible instead of at the rate")
	calibrate := fs.Bool("calibrate", false, "run the generator alone at 2x the highest target and report rate and CPU")
	keep := fs.Bool("keep", false, "calibration: keep the files it wrote")
	fs.Uint64Var(&cfg.Seed, "seed", 42, "seed")
	fs.StringVar(&cfg.RunID, "run-id", "", "run ID in request IDs (a-z0-9; default r<seed>)")
	fs.IntVar(&cfg.Agents, "agents", 2, "agents (one log file each)")
	fs.Float64Var(&cfg.RPS, "rps", 100, "total records per second")
	fs.DurationVar(&cfg.Duration, "duration", time.Minute, "scheduled length of the run")
	fs.StringVar(&cfg.Distribution, "distribution", "even", "even or skewed (agent 0 takes half)")
	fs.StringVar(&cfg.Format, "format", "alternate", "alternate, mixed, json or clf")
	fs.IntVar(&cfg.Services, "services", 24, "number of services and routers")
	fs.DurationVar(&cfg.MarkerEvery, "marker-every", time.Second, "latency marker interval per agent")
	fs.IntVar(&cfg.LatePermille, "late-permille", 5, "late events per thousand records")
	fs.DurationVar(&cfg.LateBy, "late-by", 30*time.Second, "how far behind the schedule a late event is")
	fs.IntVar(&cfg.InvalidPermille, "invalid-permille", 2, "invalid lines per thousand records")
	fs.IntVar(&cfg.SlowPermille, "slow-permille", 10, "slow (over 5 s) requests per thousand")
	fs.Var(&drop, "drop", "fault: AGENT:SEQ in the ledger but not written (repeatable)")
	fs.Var(&dup, "dup", "fault: AGENT:SEQ written twice (repeatable)")
	fs.Var(&gap, "gap", "fault: AGENT:FROM-TO not written, ledger marks a source gap (repeatable)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	t0, err := time.Parse(time.RFC3339, *start)
	if err != nil {
		return fmt.Errorf("-start: %w", err)
	}
	cfg.Start = t0

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if *calibrate {
		return calibrateRun(ctx, fs, cfg, *out, *keep)
	}
	if *out == "" {
		return errors.New("-out is required")
	}
	sum, err := gen.Run(ctx, cfg, gen.Options{Dir: *out, Pace: !*noPace,
		Faults: gen.Faults{Drop: drop, Dup: dup, Gap: gap}})
	if err != nil {
		return err
	}
	return printJSON(sum)
}

// calibrateRun defaults to the 2x burst target: 20,000 rps over 50 agents
// for 5 minutes, written to files with the system stopped.
func calibrateRun(ctx context.Context, fs *flag.FlagSet, cfg gen.Config, out string, keep bool) error {
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	if !set["rps"] {
		cfg.RPS = 20000
	}
	if !set["agents"] {
		cfg.Agents = 50
	}
	if !set["duration"] {
		cfg.Duration = 5 * time.Minute
	}
	if out == "" {
		dir, err := os.MkdirTemp("", "loadgen-calibrate-")
		if err != nil {
			return err
		}
		out = dir
	}
	if !keep {
		defer func() { _ = os.RemoveAll(out) }()
	}
	cpu0, _ := usage()
	began := time.Now()
	sum, err := gen.Run(ctx, cfg, gen.Options{Dir: out, Pace: true})
	if err != nil {
		return err
	}
	wall := time.Since(began)
	cpu1, maxRSS := usage()
	cpu := cpu1 - cpu0
	var bytes int64
	for _, a := range sum.PerAgent {
		bytes += a.FileBytes
	}
	achieved := float64(sum.Records) / wall.Seconds()
	kept := ""
	if keep {
		kept = out
	}
	return printJSON(map[string]any{
		"target_rps":        cfg.RPS,
		"agents":            cfg.Agents,
		"duration":          cfg.Duration.String(),
		"complete":          sum.Complete,
		"records":           sum.Records,
		"wall":              wall.String(),
		"achieved_rps":      achieved,
		"held_target":       sum.Complete && achieved >= 0.99*cfg.RPS,
		"cpu_seconds":       cpu.Seconds(),
		"cpu_cores_used":    cpu.Seconds() / wall.Seconds(),
		"max_rss_kib":       maxRSS,
		"file_bytes":        bytes,
		"mib_per_second":    float64(bytes) / wall.Seconds() / (1 << 20),
		"gomaxprocs":        runtime.GOMAXPROCS(0),
		"num_cpu":           runtime.NumCPU(),
		"go":                runtime.Version(),
		"files_kept_in":     kept,
		"system_under_test": "stopped",
	})
}

func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
