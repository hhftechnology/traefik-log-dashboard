package gen

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/tests/load/internal/oracle"
)

func testConfig() Config {
	return Config{Seed: 42, Agents: 3, RPS: 600, Duration: 10 * time.Second,
		LatePermille: 5, InvalidPermille: 4, SlowPermille: 10}
}

func readLedger(t *testing.T, dir string, a int) []LedgerRecord {
	t.Helper()
	f, err := os.Open(filepath.Join(dir, LedgerName(a)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var out []LedgerRecord
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var r LedgerRecord
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func run(t *testing.T, cfg Config, f Faults) (string, Summary) {
	t.Helper()
	dir := t.TempDir()
	s, err := Run(context.Background(), cfg, Options{Dir: dir, Faults: f})
	if err != nil {
		t.Fatal(err)
	}
	return dir, s
}

func TestDeterministicOutput(t *testing.T) {
	cfg := testConfig()
	a, _ := run(t, cfg, Faults{})
	b, _ := run(t, cfg, Faults{})
	for agent := range cfg.Agents {
		la, err := os.ReadFile(filepath.Join(a, LogName(agent)))
		if err != nil {
			t.Fatal(err)
		}
		lb, err := os.ReadFile(filepath.Join(b, LogName(agent)))
		if err != nil {
			t.Fatal(err)
		}
		if len(la) == 0 || !bytes.Equal(la, lb) {
			t.Fatalf("agent %d: logs differ between runs with the same seed (%d and %d bytes)", agent, len(la), len(lb))
		}
		ra, rb := readLedger(t, a, agent), readLedger(t, b, agent)
		if len(ra) != len(rb) {
			t.Fatalf("agent %d: ledger lengths differ", agent)
		}
		for i := range ra {
			ra[i].AppendMonoNS, rb[i].AppendMonoNS = 0, 0 // the only wall-clock field
			if ra[i] != rb[i] {
				t.Fatalf("agent %d: ledger record %d differs: %+v / %+v", agent, i, ra[i], rb[i])
			}
		}
	}
	other := cfg
	other.Seed = 43
	c, _ := run(t, other, Faults{})
	la, _ := os.ReadFile(filepath.Join(a, LogName(0)))
	lc, _ := os.ReadFile(filepath.Join(c, LogName(0)))
	if bytes.Equal(la, lc) {
		t.Fatal("a different seed gave the same file")
	}
}

func TestRecordIsAFunctionOfSeedAgentSeq(t *testing.T) {
	cfg := testConfig()
	if err := cfg.Normalize(); err != nil {
		t.Fatal(err)
	}
	first := string(cfg.Record(2, 777, nil).Line)
	for seq := uint64(1); seq < 50; seq++ {
		cfg.Record(1, seq, nil)
	}
	if got := string(cfg.Record(2, 777, nil).Line); got != first {
		t.Fatal("a record depends on what was generated before it")
	}
}

var docRanges = []netip.Prefix{
	netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("2001:db8::/32"),
}

func inDocRange(s string) bool {
	s = strings.TrimPrefix(s, "[")
	if i := strings.Index(s, "]"); i >= 0 {
		s = s[:i]
	}
	ip, err := netip.ParseAddr(s)
	if err != nil {
		return false
	}
	for _, p := range docRanges {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

type traefikJSON struct {
	ClientHost       string
	DownstreamStatus int
	Duration         int64
	RequestHost      string
	RequestPath      string
	ServiceName      string
	StartUTC         time.Time
	Authorization    string `json:"request_Authorization"`
	XRequestID       string `json:"request_X-Request-Id"`
}

func TestContentMix(t *testing.T) {
	cfg := Config{Seed: 7, Agents: 2, RPS: 2000, Duration: 10 * time.Second,
		LatePermille: 5, InvalidPermille: 4, SlowPermille: 10, Format: "mixed"}
	dir, sum := run(t, cfg, Faults{})
	seen := map[string]int{}
	services := map[string]bool{}
	for a := range cfg.Agents {
		data, err := os.ReadFile(filepath.Join(dir, LogName(a)))
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range readLedger(t, dir, a) {
			line := data[r.Offset : r.Offset+int64(r.Len)]
			if line[len(line)-1] != '\n' || bytes.IndexByte(line[:len(line)-1], '\n') >= 0 {
				t.Fatalf("%s: not exactly one line", r.RequestID)
			}
			body := line[:len(line)-1]
			if r.Kind == KindInvalid {
				seen["invalid"]++
				var v traefikJSON
				if json.Unmarshal(body, &v) == nil && len(body) <= 64*1024 {
					t.Fatalf("%s: an invalid line parses as JSON", r.RequestID)
				}
				if len(body) > 64*1024 {
					seen["over-long"]++
				}
				continue
			}
			if !bytes.Contains(body, []byte(r.RequestID)) {
				t.Fatalf("%s: the line does not carry its request ID", r.RequestID)
			}
			services[r.Service] = true
			seen[oracle.StatusClass(r.Status)]++
			if r.Late {
				seen["late"]++
			}
			if r.Kind == KindMarker {
				seen["marker"]++
				if !bytes.Contains(body, []byte("/load/marker/")) {
					t.Fatalf("%s: a marker without the marker path", r.RequestID)
				}
			}
			if r.Format == FormatCLF {
				seen["clf"]++
				host := string(body[:bytes.IndexByte(body, ' ')])
				if strings.HasPrefix(host, "[") {
					seen["bracketed"]++
				}
				if !inDocRange(host) {
					t.Fatalf("%s: client %s is outside the documentation ranges", r.RequestID, host)
				}
				continue
			}
			seen["json"]++
			var v traefikJSON
			if err := json.Unmarshal(body, &v); err != nil {
				t.Fatalf("%s: %v", r.RequestID, err)
			}
			if !v.StartUTC.Equal(r.EventTime) || v.XRequestID != r.RequestID || v.ServiceName != r.Service || v.DownstreamStatus != r.Status {
				t.Fatalf("%s: line and ledger disagree", r.RequestID)
			}
			if !inDocRange(v.ClientHost) {
				t.Fatalf("%s: client %s is outside the documentation ranges", r.RequestID, v.ClientHost)
			}
			if strings.Contains(v.ClientHost, ":") {
				seen["ipv6"]++
			}
			if strings.HasPrefix(v.RequestHost, "[") {
				seen["bracketed"]++
			}
			if v.Duration > int64(5*time.Second) {
				seen["slow"]++
			}
			if v.Authorization == "REDACTED" {
				seen["redacted"]++
			}
		}
	}
	for _, k := range []string{"json", "clf", "ipv6", "bracketed", "0", "2xx", "3xx", "4xx", "5xx",
		"slow", "redacted", "late", "invalid", "over-long", "marker"} {
		if seen[k] == 0 {
			t.Errorf("no %s records in %d", k, sum.Records)
		}
	}
	if len(services) < 17 {
		t.Errorf("%d services, want at least 17", len(services))
	}
	// One marker per second per agent.
	if want := cfg.Agents * int(cfg.Duration/time.Second); seen["marker"] != want {
		t.Errorf("%d markers, want %d", seen["marker"], want)
	}
}

func TestLateEventsHaveTheKnownDelay(t *testing.T) {
	cfg := testConfig()
	cfg.Format = FormatJSON
	if err := cfg.Normalize(); err != nil {
		t.Fatal(err)
	}
	period := cfg.period(0)
	found := 0
	for seq := uint64(1); seq <= cfg.AgentRecords(0); seq++ {
		ev := cfg.Record(0, seq, nil)
		sched := cfg.Start.Add(time.Duration(seq) * period)
		lag := sched.Sub(ev.EventTime)
		if ev.Late {
			found++
			if lag < cfg.LateBy-period || lag > cfg.LateBy {
				t.Fatalf("seq %d: late by %s, want %s", seq, lag, cfg.LateBy)
			}
		} else if lag > 0 || lag < -period {
			t.Fatalf("seq %d: %s off the schedule", seq, lag)
		}
	}
	if found == 0 {
		t.Fatal("no late events")
	}
}

func TestInvalidLinesNeverEnterValidTotals(t *testing.T) {
	cfg := testConfig()
	dir, sum := run(t, cfg, Faults{})
	var ledger []oracle.Record
	for a := range cfg.Agents {
		f, err := os.Open(filepath.Join(dir, LedgerName(a)))
		if err != nil {
			t.Fatal(err)
		}
		recs, err := oracle.ReadLedger(json.NewDecoder(f))
		_ = f.Close()
		if err != nil {
			t.Fatal(err)
		}
		ledger = append(ledger, recs...)
	}
	rep, err := oracle.Check(ledger, oracle.Observed{BucketSeconds: 10}, oracle.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var valid, invalid uint64
	for _, s := range sum.PerAgent {
		valid += s.Valid + s.Markers
		invalid += s.Invalid
	}
	if invalid == 0 || uint64(rep.Expected) != valid || uint64(rep.ExpectedInvalid) != invalid {
		t.Fatalf("expected valid %d invalid %d, summary valid %d invalid %d", rep.Expected, rep.ExpectedInvalid, valid, invalid)
	}
}

func TestSkewedDistribution(t *testing.T) {
	cfg := Config{Seed: 1, Agents: 5, RPS: 1000, Duration: 4 * time.Second, Distribution: "skewed"}
	_, sum := run(t, cfg, Faults{})
	if got := float64(sum.PerAgent[0].Records) / float64(sum.Records); got < 0.499 || got > 0.501 {
		t.Fatalf("agent 0 has %.3f of the traffic, want 0.5", got)
	}
	for _, s := range sum.PerAgent[1:] {
		if s.Records != sum.PerAgent[1].Records {
			t.Fatal("the other agents do not share the rest evenly")
		}
	}
}

func TestFaults(t *testing.T) {
	cfg := Config{Seed: 3, Agents: 2, RPS: 200, Duration: 5 * time.Second}
	clean, _ := run(t, cfg, Faults{})
	dir, sum := run(t, cfg, Faults{
		Drop: []SeqRef{{Agent: 0, Seq: 10}},
		Dup:  []SeqRef{{Agent: 1, Seq: 20}},
		Gap:  []SeqRange{{Agent: 1, From: 100, To: 149}},
	})
	if sum.PerAgent[0].Dropped != 1 || sum.PerAgent[1].Duplicated != 1 || sum.PerAgent[1].SourceGap != 50 {
		t.Fatalf("fault counts: %+v", sum.PerAgent)
	}
	cleanLines := func(a int) []string {
		d, _ := os.ReadFile(filepath.Join(clean, LogName(a)))
		return strings.SplitAfter(string(d), "\n")
	}
	got0, _ := os.ReadFile(filepath.Join(dir, LogName(0)))
	if strings.Count(string(got0), "\n") != strings.Count(strings.Join(cleanLines(0), ""), "\n")-1 {
		t.Fatal("the dropped line was written")
	}
	for _, r := range readLedger(t, dir, 0) {
		if r.Seq == 10 && (!r.Appended || r.SourceGap || strings.Contains(string(got0), r.RequestID+" ") || strings.Contains(string(got0), r.RequestID+"\"")) {
			t.Fatalf("drop: ledger %+v, or the line is in the file", r)
		}
	}
	got1, _ := os.ReadFile(filepath.Join(dir, LogName(1)))
	for _, r := range readLedger(t, dir, 1) {
		n := strings.Count(string(got1), "/load/"+r.RequestID+" ") + strings.Count(string(got1), "/load/marker/"+r.RequestID+" ")
		switch {
		case r.Seq == 20 && n != 2:
			t.Fatalf("dup: %d copies", n)
		case r.Seq >= 100 && r.Seq <= 149 && (r.Appended || !r.SourceGap || n != 0):
			t.Fatalf("gap: %+v written %d", r, n)
		}
	}
}

func TestPacedRate(t *testing.T) {
	if testing.Short() {
		t.Skip("timing")
	}
	cfg := Config{Seed: 1, Agents: 2, RPS: 2000, Duration: time.Second}
	dir := t.TempDir()
	start := time.Now()
	s, err := Run(context.Background(), cfg, Options{Dir: dir, Pace: true})
	if err != nil {
		t.Fatal(err)
	}
	if el := time.Since(start); el < 900*time.Millisecond || el > 3*time.Second || s.Records != 2000 {
		t.Fatalf("2000 records at 2000 rps took %s (%d records)", el, s.Records)
	}
}

func TestCancelKeepsLedgerConsistent(t *testing.T) {
	cfg := Config{Seed: 1, Agents: 1, RPS: 1000, Duration: time.Hour}
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	s, err := Run(ctx, cfg, Options{Dir: dir, Pace: true})
	if err != nil {
		t.Fatal(err)
	}
	recs := readLedger(t, dir, 0)
	if s.Complete || len(recs) == 0 || uint64(len(recs)) != s.Records {
		t.Fatalf("cancelled run: complete %v, %d ledger records, summary %d", s.Complete, len(recs), s.Records)
	}
	data, _ := os.ReadFile(filepath.Join(dir, LogName(0)))
	last := recs[len(recs)-1]
	if int64(len(data)) != last.Offset+int64(last.Len) {
		t.Fatal("the file and the ledger end at different places")
	}
}
