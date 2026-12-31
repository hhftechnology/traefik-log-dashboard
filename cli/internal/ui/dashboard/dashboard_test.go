package dashboard

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/hhftechnology/traefik-log-dashboard/cli/internal/logs"
)

func TestRender(t *testing.T) {
	if got := Render(nil, nil, 120, 40); got != "No metrics available" {
		t.Errorf("no metrics: %q", got)
	}
	metrics := &logs.Metrics{TotalRequests: 1234}
	without := Render(metrics, nil, 120, 40)
	with := Render(metrics, &logs.SystemStats{CPU: logs.CPUStats{UsagePercent: 12.5, Cores: 8}}, 120, 40)
	if !strings.Contains(without, "1,234") || strings.Contains(without, "CPU Usage") {
		t.Errorf("without system stats:\n%s", without)
	}
	if !strings.Contains(with, "12.5%") || !strings.Contains(with, "8 cores") {
		t.Errorf("with system stats:\n%s", with)
	}
}

func TestGrid(t *testing.T) {
	g := NewGrid(100, 50, 3, 2, 2)
	if g.CellWidth() != 32 || g.CellHeight() != 24 {
		t.Errorf("cells of %dx%d, want 32x24", g.CellWidth(), g.CellHeight())
	}
	if RenderRow(nil, 1) != "" || RenderColumn(nil, 1) != "" || RenderGrid(nil, 1) != "" {
		t.Error("an empty grid is not empty")
	}
	if got := RenderRow([]string{"a"}, 3); got != "a" {
		t.Errorf("one cell gained a gap: %q", got)
	}
	if got := RenderRow([]string{"a", "b"}, 3); got != "a   b" {
		t.Errorf("row %q", got)
	}
	got := RenderGrid([][]string{{"a", "b"}, {"c", "d"}}, 1)
	if top, bottom := strings.Index(got, "a b"), strings.Index(got, "c d"); top < 0 || bottom < top || lipgloss.Height(got) < 3 {
		t.Errorf("grid %q", got)
	}
}

func TestTextHelpers(t *testing.T) {
	for _, tc := range []struct {
		in   string
		max  int
		want string
	}{{"abc", 3, "abc"}, {"abcdef", 5, "ab..."}, {"abcdef", 2, "ab"}, {"abcdef", -1, ""}} {
		if got := truncate(tc.in, tc.max); got != tc.want {
			t.Errorf("truncate(%q, %d) = %q, want %q", tc.in, tc.max, got, tc.want)
		}
	}
	if padRight("ab", 4) != "ab  " || padRight("abcde", 4) != "abcde" {
		t.Error("padRight does not pad to the length")
	}
}
