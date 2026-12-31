package identity

import (
	"bytes"
	"encoding/base64"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// rfcSecret is the SHA-1 seed of RFC 6238 Appendix B.
var rfcSecret = []byte("12345678901234567890")

func TestTOTPRFC6238Vectors(t *testing.T) {
	for _, c := range []struct {
		unix int64
		want string // 8 digits, as RFC 6238 Appendix B lists them
	}{
		{59, "94287082"},
		{1111111109, "07081804"},
		{1111111111, "14050471"},
		{1234567890, "89005924"},
		{2000000000, "69279037"},
		{20000000000, "65353130"},
	} {
		step := totpStep(time.Unix(c.unix, 0))
		if got := hotp(rfcSecret, uint64(step), 8); got != c.want {
			t.Errorf("T=%d: 8 digits = %s, want %s", c.unix, got, c.want)
		}
		// Six digits are the same value mod 10^6: the last six.
		if got := totpCode(rfcSecret, step); got != c.want[2:] {
			t.Errorf("T=%d: 6 digits = %s, want %s", c.unix, got, c.want[2:])
		}
		if s, ok := matchTOTP(rfcSecret, c.want[2:], time.Unix(c.unix, 0)); !ok || s != step {
			t.Errorf("T=%d: match = %d %v, want step %d", c.unix, s, ok, step)
		}
	}
}

func TestTOTPSkewOneStep(t *testing.T) {
	now := time.Unix(1_800_000_015, 0)
	cur := totpStep(now)
	for d := int64(-3); d <= 3; d++ {
		step, ok := matchTOTP(rfcSecret, totpCode(rfcSecret, cur+d), now)
		want := d >= -1 && d <= 1
		if ok != want {
			t.Errorf("code of step %+d accepted = %v, want %v", d, ok, want)
		}
		if ok && step != cur+d {
			t.Errorf("code of step %+d matched step %d", d, step-cur)
		}
	}
}

func TestTOTPRejectsMalformedCodes(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	good := totpCode(rfcSecret, totpStep(now))
	for _, code := range []string{"", "12345", "1234567", good + " ", " " + good[1:], "12a456", "１２３４５６"} {
		if _, ok := matchTOTP(rfcSecret, code, now); ok {
			t.Errorf("code %q accepted", code)
		}
	}
}

func FuzzTOTPValidate(f *testing.F) {
	f.Add([]byte("12345678901234567890"), "123456", int64(1_800_000_000))
	f.Add([]byte{0}, "000000", int64(59))
	f.Add([]byte{}, "", int64(0))
	f.Fuzz(func(t *testing.T, secret []byte, code string, unix int64) {
		if unix < 0 || unix > 1<<40 {
			return
		}
		now := time.Unix(unix, 0)
		// Any input: no panic, and a match is always a step within the skew.
		if step, ok := matchTOTP(secret, code, now); ok {
			if d := step - totpStep(now); d < -totpSkew || d > totpSkew {
				t.Fatalf("matched step %+d outside the skew", d)
			}
			if !wellFormedCode(code) {
				t.Fatalf("malformed code %q matched", code)
			}
		}
		// The current code always matches its own step.
		cur := totpStep(now)
		if step, ok := matchTOTP(secret, totpCode(secret, cur), now); !ok || step < cur {
			t.Fatalf("current code not matched: %d %v", step, ok)
		}
	})
}

func TestOTPAuthURI(t *testing.T) {
	secret := bytes.Repeat([]byte{0xA5}, totpSecretBytes)
	u, err := url.Parse(otpauthURI("synthetic user", secret))
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if u.Scheme != "otpauth" || u.Host != "totp" || u.Path != "/"+TOTPIssuer+":synthetic user" ||
		q.Get("secret") != totpEncoding.EncodeToString(secret) || q.Get("issuer") != TOTPIssuer ||
		q.Get("algorithm") != "SHA1" || q.Get("digits") != "6" || q.Get("period") != "30" {
		t.Fatalf("otpauth URI = %s", u)
	}
	if len(totpEncoding.EncodeToString(secret)) != 32 {
		t.Fatal("a 160-bit secret is not 32 base32 characters")
	}
}

func TestRecoveryCodesFormat(t *testing.T) {
	codes, hashes := newRecoveryCodes()
	seen := map[string]bool{}
	for i, c := range codes {
		if len(c) != 19 || strings.Count(c, "-") != 3 {
			t.Fatalf("code %q is not four groups of four", c)
		}
		n, ok := normalizeRecoveryCode(c)
		if !ok || recoveryHash(n) != hashes[i] {
			t.Fatalf("code %d does not hash to its stored hash", i)
		}
		// Typed in capitals, with spaces, or without hyphens, it still matches.
		for _, typed := range []string{strings.ToUpper(c), strings.ReplaceAll(c, "-", " "), strings.ReplaceAll(c, "-", "")} {
			if m, ok := normalizeRecoveryCode(typed); !ok || m != n {
				t.Fatalf("%q does not normalize like %q", typed, c)
			}
		}
		if seen[c] {
			t.Fatal("duplicate recovery code")
		}
		seen[c] = true
	}
	for _, bad := range []string{"", "abcd-efgh-2345-678", "abcd-efgh-2345-6789-x", "abcd-efgh-2345-6781", strings.Repeat("a", 65)} {
		if _, ok := normalizeRecoveryCode(bad); ok {
			t.Errorf("%q accepted as a recovery code", bad)
		}
	}
}

func TestSecretKeySealBindsUser(t *testing.T) {
	k, err := ParseSecretKey([]byte(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32)) + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	ct := k.Seal([]byte("synthetic-secret"), "usr_a")
	if strings.Contains(ct, "synthetic") {
		t.Fatal("ciphertext holds the plaintext")
	}
	if pt, err := k.Open(ct, "usr_a"); err != nil || string(pt) != "synthetic-secret" {
		t.Fatalf("open = %q %v", pt, err)
	}
	if _, err := k.Open(ct, "usr_b"); err == nil {
		t.Fatal("a ciphertext opened for another user")
	}
	other, err := ParseSecretKey([]byte(base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{8}, 32))))
	if err != nil {
		t.Fatal(err)
	}
	if other.ID() == k.ID() {
		t.Fatal("two keys share an ID")
	}
	if _, err := other.Open(ct, "usr_a"); err == nil {
		t.Fatal("a ciphertext opened with another key")
	}
	for _, bad := range []string{"", "short", base64.StdEncoding.EncodeToString(make([]byte, 31))} {
		if _, err := ParseSecretKey([]byte(bad)); err == nil {
			t.Errorf("key file %q accepted", bad)
		}
	}
}

func TestSecretKeyGeneratedOnce(t *testing.T) {
	dir := t.TempDir()
	if _, err := LoadSecretKey(SecretKeySource{StateDir: dir}); err == nil {
		t.Fatal("a missing key loaded without generating")
	}
	k1, err := LoadSecretKey(SecretKeySource{StateDir: dir, MayGenerate: true})
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(dir, SecretKeyFileName))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("key file mode = %v, want 0600", fi.Mode().Perm())
	}
	k2, err := LoadSecretKey(SecretKeySource{StateDir: dir, MayGenerate: true})
	if err != nil || k2.ID() != k1.ID() {
		t.Fatalf("second load = %v, %v; want the same key", k2, err)
	}
	file := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(file, []byte(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{9}, 32))), 0o600); err != nil {
		t.Fatal(err)
	}
	k3, err := LoadSecretKey(SecretKeySource{File: file, StateDir: dir})
	if err != nil || k3.ID() == k1.ID() {
		t.Fatalf("configured key = %v, %v; want the file's key", k3, err)
	}
	if _, err := LoadSecretKey(SecretKeySource{File: filepath.Join(dir, "missing")}); err == nil {
		t.Fatal("a missing configured key file loaded")
	}
}
