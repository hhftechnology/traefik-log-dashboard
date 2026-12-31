package period

import (
	"testing"
	"time"
)

func TestPeriod(t *testing.T) {
	start := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)
	p := NewPeriod(start, start.Add(time.Hour))
	if p != Custom(start, start.Add(time.Hour)) || p.Duration() != time.Hour {
		t.Errorf("period %+v", p)
	}
	if !p.Contains(start.Add(time.Minute)) || p.Contains(start.Add(-time.Minute)) || p.Contains(p.End) {
		t.Error("Contains is wrong at the edges")
	}
}

func TestThisWeekStartsOnMonday(t *testing.T) {
	p := ThisWeek()
	if p.Start.Weekday() != time.Monday || p.Start.Hour() != 0 || p.Duration() > 7*24*time.Hour+time.Hour {
		t.Errorf("this week runs from %s to %s", p.Start, p.End)
	}
}
