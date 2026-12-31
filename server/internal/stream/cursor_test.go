package stream

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestCursorRoundTrip(t *testing.T) {
	k := newSigner()
	for _, c := range []cursor{
		{agentID: "a", epoch: 1, seq: 0},
		{agentID: "agent-with-dashes_and_1", epoch: 1 << 62, seq: 123456789},
		{agentID: strings.Repeat("x", 64), epoch: 3, seq: 1 << 40},
	} {
		text := k.encode(c)
		if len(text) > maxCursorLen {
			t.Fatalf("cursor %q is longer than the contract allows", text)
		}
		got, issued, err := k.decode(text)
		if err != nil || !issued || got != c {
			t.Errorf("decode(encode(%+v)) = %+v, %v, %v", c, got, issued, err)
		}
	}
}

func TestCursorFromAnotherProcessIsNotIssued(t *testing.T) {
	c := cursor{agentID: "agent-1", epoch: 7, seq: 9}
	got, issued, err := newSigner().decode(newSigner().encode(c))
	if err != nil || issued || got.agentID != "agent-1" {
		t.Fatalf("decode = %+v, issued %v, %v; want the agent ID read and not issued", got, issued, err)
	}
}

func TestCursorAlteredIsNotIssued(t *testing.T) {
	k := newSigner()
	b, _ := base64.RawURLEncoding.DecodeString(k.encode(cursor{agentID: "agent-1", epoch: 7, seq: 9}))
	b[len(b)-macBytes-1]++ // the seq's last byte
	if _, issued, err := k.decode(base64.RawURLEncoding.EncodeToString(b)); err != nil || issued {
		t.Fatalf("an altered cursor decoded as issued (%v)", err)
	}
}

func TestCursorRejectsGarbage(t *testing.T) {
	k := newSigner()
	for _, s := range []string{
		"", "not base64!", "c1-agent-1-g1-o00000010", strings.Repeat("A", maxCursorLen+1),
		base64.RawURLEncoding.EncodeToString([]byte{2, 1, 'a'}),
		base64.RawURLEncoding.EncodeToString([]byte{1, 3, 'a'}),
		base64.RawURLEncoding.EncodeToString(append([]byte{1, 2, '-', 'a'}, make([]byte, 32)...)),
	} {
		if _, _, err := k.decode(s); err == nil {
			t.Errorf("decode(%q) accepted it", s)
		}
	}
}
