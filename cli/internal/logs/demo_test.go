package logs

import (
	"math/rand"
	"reflect"
	"testing"
	"time"
)

// checkDemoDistribution asserts the shape of v3 demo data (F-CLI-040): the
// status classes and their rough shares, the fixed fields, and the ranges of
// durations and timestamps.
func checkDemoDistribution(t *testing.T, got []TraefikLog, now time.Time) {
	t.Helper()
	share := map[int]float64{200: 0.70, 201: 0.15, 304: 0.05, 404: 0.05, 400: 0.03, 500: 0.02}
	counts := map[int]int{}
	for i, l := range got {
		if _, ok := share[l.DownstreamStatus]; !ok {
			t.Fatalf("log %d: status %d not in the v3 demo set", i, l.DownstreamStatus)
		}
		counts[l.DownstreamStatus]++
		if l.OriginStatus != l.DownstreamStatus {
			t.Fatalf("log %d: origin status %d differs from downstream %d", i, l.OriginStatus, l.DownstreamStatus)
		}
		if l.RequestHost != "example.com" || l.RequestScheme != "https" || l.RequestPort != "443" ||
			l.RequestProtocol != "HTTP/1.1" || l.RequestUserAgent != "Mozilla/5.0" {
			t.Fatalf("log %d: fixed fields changed: %+v", i, l)
		}
		if l.Duration < 0 || l.Duration >= int64(2500*time.Millisecond) {
			t.Fatalf("log %d: duration %d outside 0..2.5s", i, l.Duration)
		}
		if l.OriginDuration+l.Overhead != l.Duration {
			t.Fatalf("log %d: origin duration + overhead != duration", i)
		}
		if l.RequestCount < 1 || l.RequestCount > 10 {
			t.Fatalf("log %d: request count %d outside 1..10", i, l.RequestCount)
		}
		ts, err := time.Parse(time.RFC3339, l.StartUTC)
		if err != nil || l.StartLocal != l.StartUTC {
			t.Fatalf("log %d: bad timestamp %q / %q", i, l.StartUTC, l.StartLocal)
		}
		if ts.After(now) || ts.Before(now.Add(-61*time.Minute)) {
			t.Fatalf("log %d: timestamp %s not within the hour before %s", i, ts, now)
		}
	}
	for status, want := range share {
		gotShare := float64(counts[status]) / float64(len(got))
		if gotShare < want-0.03 || gotShare > want+0.03 {
			t.Errorf("status %d share %.3f, want about %.2f", status, gotShare, want)
		}
	}
}

// TestGenerateDemoLogsDistributionUnchanged pins the output of the
// unseeded generator the d key uses.
func TestGenerateDemoLogsDistributionUnchanged(t *testing.T) {
	checkDemoDistribution(t, GenerateDemoLogs(5000), time.Now().Add(time.Second))
}

// TestGenerateDemoLogsWithIsSeedable checks the test seam: the same seed and
// clock give the same logs, with the same distribution.
func TestGenerateDemoLogsWithIsSeedable(t *testing.T) {
	now := time.Date(2026, 1, 15, 12, 55, 0, 0, time.UTC)
	a := GenerateDemoLogsWith(rand.New(rand.NewSource(7)), now, 5000)
	b := GenerateDemoLogsWith(rand.New(rand.NewSource(7)), now, 5000)
	if !reflect.DeepEqual(a, b) {
		t.Fatal("same seed and clock gave different demo logs")
	}
	checkDemoDistribution(t, a, now)
}
