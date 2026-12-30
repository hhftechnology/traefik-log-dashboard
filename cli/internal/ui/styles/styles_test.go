package styles

import "testing"

func TestFormatNumber(t *testing.T) {
	for n, want := range map[int]string{0: "0", 999: "999", 1000: "1,000", 45067: "45,067", 7008009: "7,008,009"} {
		if got := FormatNumber(n); got != want {
			t.Errorf("FormatNumber(%d) = %s, want %s", n, got, want)
		}
	}
}

func TestProgressBarStaysInItsWidth(t *testing.T) {
	for _, tc := range []struct {
		percent float64
		width   int
		want    string
	}{{50, 4, "██░░"}, {250, 4, "████"}, {-10, 4, "░░░░"}, {50, -3, ""}} {
		if got := ProgressBar(tc.percent, tc.width); got != tc.want {
			t.Errorf("ProgressBar(%v, %d) = %q, want %q", tc.percent, tc.width, got, tc.want)
		}
	}
}

func TestStatusBadge(t *testing.T) {
	for status, want := range map[int]string{204: " 2xx ", 301: " 3xx ", 404: " 4xx ", 503: " 5xx ", 0: "???", 700: "???"} {
		if got := StatusBadge(status); got != want {
			t.Errorf("StatusBadge(%d) = %q, want %q", status, got, want)
		}
	}
}
