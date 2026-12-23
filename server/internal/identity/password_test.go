package identity

import (
	"strings"
	"testing"
)

func TestArgon2idRoundTrip(t *testing.T) {
	h := NewArgon2id()
	enc, err := h.Hash("synthetic-password-0001")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(enc, "$argon2id$v=19$m=19456,t=2,p=1$") {
		t.Fatalf("encoded = %q", enc)
	}
	if strings.Contains(enc, "synthetic-password-0001") {
		t.Fatal("the hash holds the password")
	}
	for pw, want := range map[string]bool{"synthetic-password-0001": true, "synthetic-password-0002": false, "": false} {
		ok, err := h.Verify(enc, pw)
		if err != nil || ok != want {
			t.Errorf("Verify(%q) = %v, %v; want %v", pw, ok, err, want)
		}
	}
	other, _ := h.Hash("synthetic-password-0001")
	if other == enc {
		t.Fatal("two hashes of one password share a salt")
	}
	for _, bad := range []string{"", "$argon2i$v=19$m=1,t=1,p=1$AA$AA", "$argon2id$v=19$m=0,t=1,p=1$AA$AA", "plain"} {
		if _, err := h.Verify(bad, "x"); err == nil {
			t.Errorf("Verify accepted %q", bad)
		}
	}
}
