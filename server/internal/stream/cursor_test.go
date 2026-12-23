package stream

import (
	"strings"
	"testing"
)

func TestCursorRoundTrip(t *testing.T) {
	for _, c := range []cursor{
		{agentID: "agent-1", generation: 1, offset: 0},
		{agentID: "agent-1", generation: 1, offset: 1290, skip: 3},
		{agentID: "a-g1-o5", generation: 1, offset: 12345678901, skip: 1},
		{agentID: "web-s5", generation: 2, offset: 7},
		{agentID: strings.Repeat("x", 64), generation: 1, offset: 1 << 50, skip: maxSkip},
	} {
		s := c.String()
		got, err := parseCursor(s)
		if err != nil || got != c {
			t.Errorf("%s: parsed %+v, %v; want %+v", s, got, err, c)
		}
	}
	if got := (cursor{agentID: "agt-fixture-1", generation: 1, offset: 1290}).String(); got != "c1-agt-fixture-1-g1-o00001290" {
		t.Errorf("String = %s, want the fixtures' form", got)
	}
}

func TestParseCursorRejects(t *testing.T) {
	for _, s := range []string{
		"", "c1-", "c2-agent-1-g1-o1", "c1-agent-1-g0-o1", "c1-agent-1-g1-o-1", "c1-agent-1-g1-o1-s0",
		"c1-agent-1-g1-o1-s2147483649", "c1-agent-1-g1-o1-x1", "c1--g1-o1", "c1-_a-g1-o1",
		"c1-" + strings.Repeat("x", 65) + "-g1-o1", "c1-agent-1-g1-o1234567890123456789",
		"c1-agent-1-g1-o1-s1-s1", "c1-agent 1-g1-o1", "c1-agent-1-g1-o+1",
	} {
		if c, err := parseCursor(s); err == nil {
			t.Errorf("%q parsed as %+v", s, c)
		}
	}
}

func FuzzParseCursor(f *testing.F) {
	f.Add("c1-agent-1-g1-o00001290")
	f.Add("c1-agent-1-g1-o00001290-s3")
	f.Fuzz(func(t *testing.T, s string) {
		c, err := parseCursor(s)
		if err != nil {
			return
		}
		again, err := parseCursor(c.String())
		if err != nil || again != c {
			t.Fatalf("%q -> %+v -> %q -> %+v, %v", s, c, c.String(), again, err)
		}
	})
}
