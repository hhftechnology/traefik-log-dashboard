package identity

import (
	"strings"
	"testing"
	"time"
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

func TestPasswordHashPHCFormat(t *testing.T) {
	h := NewArgon2id()
	enc, err := h.Hash("synthetic-password-0001")
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(enc, "$")
	if len(parts) != 6 || parts[1] != "argon2id" || parts[2] != "v=19" || parts[3] != "m=19456,t=2,p=1" {
		t.Fatalf("encoded = %q, want $argon2id$v=19$m=19456,t=2,p=1$salt$key", enc)
	}
	salt, err := b64.DecodeString(parts[4])
	if err != nil || len(salt) != 16 {
		t.Fatalf("salt = %q (%d bytes), want 16 bytes", parts[4], len(salt))
	}
	key, err := b64.DecodeString(parts[5])
	if err != nil || len(key) != 32 {
		t.Fatalf("key = %q (%d bytes), want 32 bytes", parts[5], len(key))
	}
	if h.NeedsRehash(enc) {
		t.Fatal("a fresh hash needs a rehash")
	}
	long := strings.Repeat("x", MaxPasswordBytes+1)
	if _, err := h.Hash(long); err != ErrPasswordTooLong {
		t.Fatalf("Hash of %d bytes: %v, want ErrPasswordTooLong", len(long), err)
	}
	if ok, err := h.Verify(enc, long); ok || err != nil {
		t.Fatalf("Verify of %d bytes = %v, %v", len(long), ok, err)
	}
}

func TestHashesAreBounded(t *testing.T) {
	h := NewArgon2id()
	if c := cap(h.sem); c < 2 || c > 4 {
		t.Fatalf("at most %d hashes at once, want 2 to 4", c)
	}
	// Fill every slot: a hash must wait until one is free.
	for range cap(h.sem) {
		h.sem <- struct{}{}
	}
	done := make(chan struct{})
	go func() {
		_, _ = h.Hash("synthetic-password-0001")
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("a hash ran with every slot taken")
	case <-time.After(50 * time.Millisecond):
	}
	<-h.sem
	<-done
}

func TestProgressiveDelay(t *testing.T) {
	f := &failures{seen: map[string]failure{}}
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	var got []time.Duration
	for i := range 9 {
		got = append(got, f.add("u", now.Add(time.Duration(i)*time.Second)))
	}
	want := []time.Duration{0, 0, 250 * time.Millisecond, 500 * time.Millisecond, time.Second, 2 * time.Second,
		4 * time.Second, 4 * time.Second, 4 * time.Second}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("delays = %v, want %v", got, want)
		}
	}
	if d := f.add("u", now.Add(failureMemory+time.Minute)); d != 0 {
		t.Fatalf("after a quiet spell the delay is %v, want 0", d)
	}
	f.reset("u")
	if d := f.add("other", now); d != 0 {
		t.Fatalf("another name starts with a delay of %v", d)
	}
}

func TestPasswordPolicy(t *testing.T) {
	for pw, want := range map[string]bool{
		strings.Repeat("a", 14):                 false,
		strings.Repeat("a", 15):                 true,
		strings.Repeat("é", 15):                 true, // characters, not bytes
		strings.Repeat("a", MaxPasswordBytes):   true,
		strings.Repeat("a", MaxPasswordBytes+1): false,
		"\xff" + strings.Repeat("a", 15):        false,
	} {
		if err := CheckPassword(pw, false); (err == nil) != want {
			t.Errorf("CheckPassword(%d bytes) = %v, want ok %v", len(pw), err, want)
		}
	}
	if err := CheckPassword("12345678", true); err != nil {
		t.Errorf("8 characters with a second factor: %v", err)
	}
	if Permissions("viewer")[0] != "account:read" || len(Permissions("nobody")) != 0 {
		t.Fatal("role permissions")
	}
}
