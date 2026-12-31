package agentclient

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestStatusErrorText(t *testing.T) {
	if got := (&StatusError{Code: 500}).Error(); got != "agent answered 500" {
		t.Errorf("no detail: %q", got)
	}
	if got := (&StatusError{Code: 500, Detail: "disk full"}).Error(); !strings.Contains(got, "disk full") {
		t.Errorf("the detail is lost: %q", got)
	}
}

func TestRetryAfter(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  time.Duration
	}{
		{"", 0}, {"soon", 0}, {"-5", 0}, {"1", time.Second},
		{time.Now().Add(-time.Hour).UTC().Format(http.TimeFormat), 0},
		{time.Now().Add(24 * time.Hour).UTC().Format(http.TimeFormat), -1},
	} {
		if got := retryAfter(tc.value); got != tc.want {
			t.Errorf("retryAfter(%q) = %s, want %s", tc.value, got, tc.want)
		}
	}
}

func TestVersionOrder(t *testing.T) {
	ordered := []string{"1.0.0-alpha", "1.0.0-beta", "1.0.0", "1.0.1", "1.2.0", "v2.0.0+build.5"}
	for i := range ordered {
		for j := range ordered {
			a, okA := parseVersion(ordered[i])
			b, okB := parseVersion(ordered[j])
			if !okA || !okB || a.less(b) != (i < j) {
				t.Errorf("%s before %s: %v", ordered[i], ordered[j], a.less(b))
			}
		}
	}
	for _, bad := range []string{"dev", "1.2", "1.x.3"} {
		if _, ok := parseVersion(bad); ok {
			t.Errorf("%q was read as a version", bad)
		}
	}
	if orUnknown("") != "unknown" || orUnknown("4.0.0") != "4.0.0" {
		t.Error("orUnknown")
	}
}
