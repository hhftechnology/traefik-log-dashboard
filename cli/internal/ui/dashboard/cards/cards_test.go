package cards

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/hhftechnology/traefik-log-dashboard/cli/internal/logs"
)

// wants fails for each phrase the card does not show.
func wants(t *testing.T, card string, phrases ...string) {
	t.Helper()
	for _, p := range phrases {
		if !strings.Contains(card, p) {
			t.Errorf("the card lacks %q:\n%s", p, card)
		}
	}
}

// Below 40 columns these cards are left out rather than drawn broken.
func TestNarrowCardsAreLeftOut(t *testing.T) {
	for name, got := range map[string]string{
		"backends":      RenderBackends(nil, 39),
		"routers":       RenderRouters(nil, 39),
		"errors":        RenderErrors(nil, 39),
		"error summary": RenderErrorSummary(&logs.Metrics{}, 39),
		"system":        RenderSystemStats(nil, 39),
		"health":        RenderSystemHealth(nil, 39),
		"timeline":      RenderTimeline(nil, &logs.Metrics{}, 39),
		"distribution":  RenderRequestDistribution([]TimeBucket{{Count: 1}}, 39),
	} {
		if got != "" {
			t.Errorf("%s drawn in 39 columns:\n%s", name, got)
		}
	}
}

// With nothing to show, a card says so.
func TestEmptyCardsSaySo(t *testing.T) {
	const w = 80
	for _, tc := range []struct{ name, card, want string }{
		{"backends", RenderBackends(nil, w), "No service data available"},
		{"routers", RenderRouters(nil, w), "No router data available"},
		{"errors", RenderErrors(nil, w), "No errors detected"},
		{"error summary", RenderErrorSummary(&logs.Metrics{Status2xx: 3}, w), "No errors in current period"},
		{"system", RenderSystemStats(nil, w), "System stats unavailable"},
		{"health", RenderSystemHealth(nil, w), "Health check unavailable"},
		{"timeline", RenderTimeline(nil, &logs.Metrics{}, w), "No timeline data available"},
		{"timeline without times", RenderTimeline([]logs.TraefikLog{{StartUTC: "?"}}, &logs.Metrics{}, w), "Insufficient data for timeline"},
		{"distribution", RenderRequestDistribution([]TimeBucket{{Time: time.Now()}}, w), "No requests in period"},
		{"top routes", RenderTopRoutes(nil, w), "No routes data"},
		{"status codes", RenderStatusCodes(0, 0, 0, 0, 0, w), "No data"},
	} {
		t.Run(tc.name, func(t *testing.T) { wants(t, tc.card, tc.want) })
	}
	if got := RenderRequestDistribution(nil, w); got != "" {
		t.Errorf("distribution of no buckets: %q", got)
	}
}

// A ranking shows eight rows, cuts long names and counts the rest.
func TestRankingsAreCut(t *testing.T) {
	long := strings.Repeat("n", 60)
	services := []logs.ServiceMetric{{Name: long, AvgDuration: 1500}}
	routers := []logs.RouterMetric{{Name: long, AvgDuration: 1500}}
	for range 10 {
		services = append(services, logs.ServiceMetric{Name: "svc"})
		routers = append(routers, logs.RouterMetric{Name: "rt"})
	}
	for name, tc := range map[string]struct{ card, more string }{
		"services": {RenderBackends(services, 100), "... and 3 more services"},
		"routers":  {RenderRouters(routers, 100), "... and 3 more routers"},
	} {
		t.Run(name, func(t *testing.T) {
			wants(t, tc.card, tc.more, strings.Repeat("n", 35)+"...", "1.50s")
			if strings.Contains(tc.card, long) {
				t.Error("the long name was not cut")
			}
		})
	}
}

func TestErrorsCard(t *testing.T) {
	entry := logs.TraefikLog{
		DownstreamStatus: 502, RequestMethod: "PROPFIND", RequestPath: "/" + strings.Repeat("p", 90),
		ClientHost: "2001:db8:1111:2222:3333:4444:5555:6666", RouterName: "a-router-with-a-long-name@docker",
	}
	list := []logs.TraefikLog{entry}
	for range 7 {
		list = append(list, logs.TraefikLog{DownstreamStatus: 404, RequestMethod: "GET", RequestPath: "/missing"})
	}
	wants(t, RenderErrors(list, 120), "502", "PROPFIN ", "2001:db8:1111:222...", "Router: a-router-with-a-l... | Service: -", "... and 2 more errors")
}

func TestErrorSummaryCard(t *testing.T) {
	card := RenderErrorSummary(&logs.Metrics{Status4xx: 3, Status5xx: 1}, 80)
	wants(t, card, "4xx:      3", "5xx:      1", strings.Repeat("█", 30)+strings.Repeat("░", 10))
}

func TestStatusCodesCard(t *testing.T) {
	wants(t, RenderStatusCodes(90, 5, 3, 2, 2.5, 80), "90 (90.0%)", "5 (5.0%)", "3 (3.0%)", "2 (2.0%)", "2.50%")
}

func TestSystemCards(t *testing.T) {
	stats := func(cpu, mem, disk float64) *SystemStats {
		return &SystemStats{
			CPU:    CPUStats{UsagePercent: cpu, Cores: 4},
			Memory: MemoryStats{Total: 8 << 30, Used: 512, UsedPercent: mem},
			Disk:   DiskStats{Total: 2 << 40, Used: 3 << 20, UsedPercent: disk},
		}
	}
	wants(t, RenderSystemStats(stats(120, 80, 10), 80), "4 cores", "512 B / 8.0 GB", "3.0 MB / 2.0 TB", strings.Repeat("█", 40))
	wants(t, RenderSystemStats(stats(50, 50, 50), 40), strings.Repeat("█", 10)+strings.Repeat("░", 10))

	for _, tc := range []struct {
		name           string
		cpu, mem, disk float64
		want           []string
	}{
		{"idle", 5, 10, 20, []string{"Overall Health: Excellent (90%)", "CPU: ✓ OK"}},
		{"busy", 30, 40, 50, []string{"Overall Health: Good (62%)"}},
		{"high disk", 40, 60, 85, []string{"Overall Health: Fair (43%)", "Memory: ⚠ High", "Disk space is running low"}},
		{"loaded", 85, 70, 60, []string{"Overall Health: Poor (26%)", "CPU usage is high"}},
		{"full", 95, 95, 95, []string{"Overall Health: Critical (5%)", "Memory usage is high", "Disk space is critically low"}},
	} {
		t.Run(tc.name, func(t *testing.T) { wants(t, RenderSystemHealth(stats(tc.cpu, tc.mem, tc.disk), 90), tc.want...) })
	}
	if got := formatBytes(1 << 62); got != "4096.0 PB" && got != "4.0 PB" {
		t.Errorf("beyond the last unit: %s", got)
	}
}

func TestTimelineBuckets(t *testing.T) {
	at := func(hhmm string) logs.TraefikLog { return logs.TraefikLog{StartUTC: "2026-01-15T" + hhmm + ":00Z"} }
	entries := []logs.TraefikLog{at("12:07"), at("12:01"), {StartUTC: "not a time"}, at("12:08"), at("14:31")}
	buckets := groupByTimeBucket(entries, 5*time.Minute)
	if first := buckets[0]; first.Time.Format("15:04") != "12:00" || first.Count != 1 || buckets[1].Count != 2 || buckets[2].Count != 0 {
		t.Fatalf("first buckets %+v", buckets[:3])
	}
	total := 0
	for _, b := range buckets {
		total += b.Count
	}
	if total != 4 {
		t.Errorf("the buckets hold %d records, want the 4 with a time", total)
	}
	wants(t, RenderTimeline(entries, &logs.Metrics{RequestsPerSec: 1.5}, 80), "Peak: 2 req/5min", "Current: 1.5 req/sec", "12:00 → 14:35 (2h 35m)")
	wants(t, RenderRequestDistribution(buckets, 80), "14:30     1", strings.Repeat("█", 20)+strings.Repeat("░", 20))
	wants(t, RenderRequestDistribution(buckets[:2], 80), "12:00     1", "12:05     2")

	if got := groupByTimeBucket(nil, time.Minute); got != nil {
		t.Errorf("no records gave %v", got)
	}
}

func TestSparkline(t *testing.T) {
	buckets := make([]TimeBucket, 20)
	for i := range buckets {
		buckets[i].Count = i
	}
	if got := renderSparkline(buckets, 10, 19); len([]rune(got)) != 10 {
		t.Errorf("20 buckets in 10 cells drew %q", got)
	}
	if got := renderSparkline([]TimeBucket{{Count: 0}, {Count: 6}, {Count: 10}}, 10, 10); got != " ▅█" {
		t.Errorf("levels %q", got)
	}
	if renderSparkline(buckets, 4, 19) != "" || renderSparkline(nil, 10, 1) != "" {
		t.Error("a sparkline was drawn with no room or no data")
	}
	if got := renderSparkline(make([]TimeBucket, 3), 10, 0); got != "   " {
		t.Errorf("all-zero buckets drew %q", got)
	}
	if got := sampleBuckets(buckets, 30); len(got) != 20 {
		t.Errorf("sampling into more room gave %d buckets", len(got))
	}
	if calculateAverage(nil) != 0 {
		t.Error("the average of nothing is not 0")
	}
}

func TestFormatting(t *testing.T) {
	for n, want := range map[int]string{999: "999", 12034: "12,034", 1002003: "1,002,003"} {
		if got := formatNumber(n); got != want {
			t.Errorf("formatNumber(%d) = %s, want %s", n, got, want)
		}
	}
	for _, tc := range []struct {
		in   string
		max  int
		want string
	}{{"abcdef", 0, ""}, {"abcdef", 2, "ab"}, {"abcdef", 5, "ab..."}, {"abc", 5, "abc"}} {
		if got := truncate(tc.in, tc.max); got != tc.want {
			t.Errorf("truncate(%q, %d) = %q, want %q", tc.in, tc.max, got, tc.want)
		}
	}
	if got := renderProgressBar(2, 6, true); got != "██████" {
		t.Errorf("a bar past 100%% drew %q", got)
	}
	if renderProgressBar(1, 4, false) != "" || renderColoredBar(1, 4, lipgloss.NewStyle()) != "" {
		t.Error("a bar was drawn in under 5 cells")
	}
	if got := renderColoredBar(2, 5, lipgloss.NewStyle()); got != "█████" {
		t.Errorf("a coloured bar past 100%% drew %q", got)
	}
	if lines := strings.Split(RenderWithHeight("Title", "body", 30, 12), "\n"); len(lines) < 12 {
		t.Errorf("a card of height 12 has %d lines", len(lines))
	}
}
