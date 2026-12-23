package apitime

import (
	"encoding/json"
	"testing"
	"time"
)

func TestMarshalUsesMillisecondsInUTC(t *testing.T) {
	cases := []struct {
		in   time.Time
		want string
	}{
		{time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), `"2026-01-02T03:04:05.000Z"`},
		{time.Date(2026, 1, 2, 3, 4, 5, 790_000_000, time.UTC), `"2026-01-02T03:04:05.790Z"`},
		{time.Date(2026, 1, 2, 3, 4, 5, 678_999_999, time.UTC), `"2026-01-02T03:04:05.678Z"`},
		{time.Date(2026, 1, 2, 5, 4, 5, 0, time.FixedZone("x", 2*3600)), `"2026-01-02T03:04:05.000Z"`},
	}
	for _, c := range cases {
		got, err := json.Marshal(New(c.in))
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != c.want {
			t.Errorf("Marshal(%v) = %s, want %s", c.in, got, c.want)
		}
	}
}

func TestRoundTripKeepsTheText(t *testing.T) {
	for _, s := range []string{`"2026-01-02T00:00:00.000Z"`, `"2026-01-02T03:04:07.010Z"`, `"2026-01-02T03:04:05.678Z"`} {
		var v Time
		if err := json.Unmarshal([]byte(s), &v); err != nil {
			t.Fatalf("Unmarshal(%s): %v", s, err)
		}
		got, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != s {
			t.Errorf("round trip of %s gave %s", s, got)
		}
	}
}

func TestUnmarshalAcceptsAnyRFC3339(t *testing.T) {
	var v Time
	if err := json.Unmarshal([]byte(`"2026-01-02T05:04:05+02:00"`), &v); err != nil {
		t.Fatal(err)
	}
	if got := v.String(); got != "2026-01-02T03:04:05.000Z" {
		t.Errorf("got %s", got)
	}
}

func TestUnmarshalRejectsBadInput(t *testing.T) {
	for _, s := range []string{`"yesterday"`, `12`, `"2026-01-02"`, `"`} {
		var v Time
		if err := json.Unmarshal([]byte(s), &v); err == nil {
			t.Errorf("Unmarshal(%s) succeeded", s)
		}
	}
}

func TestNullLeavesTheValue(t *testing.T) {
	v := New(time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC))
	if err := v.UnmarshalJSON([]byte("null")); err != nil {
		t.Fatal(err)
	}
	if v.IsZero() {
		t.Error("null cleared the value")
	}
}

func TestMarshalRejectsYearsOutsideRFC3339(t *testing.T) {
	if _, err := json.Marshal(New(time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC))); err == nil {
		t.Error("year 10000 was written")
	}
}

// TestBindQueryParameter: a date-time query parameter binds through the
// generated bindings' Binder.
func TestBindQueryParameter(t *testing.T) {
	var got Time
	if err := got.Bind("2026-01-02T10:00:00.000Z"); err != nil || !got.Equal(time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("Bind = %v, %v", got, err)
	}
	if err := got.Bind("2026-01-02"); err == nil {
		t.Fatal("a date without a time was accepted")
	}
}
