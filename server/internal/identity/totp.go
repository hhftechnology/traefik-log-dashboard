package identity

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1" //nolint:gosec // RFC 6238 authenticators use HMAC-SHA1; HMAC keeps it sound
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"net/url"
	"time"
)

// Authenticator code parameters: RFC 6238 with the settings every common
// authenticator app supports.
const (
	TOTPPeriod = 30 * time.Second
	TOTPDigits = 6
	// totpSkew accepts the code of one step before and one after the
	// current one, for clocks that drift.
	totpSkew = 1
	// totpSecretBytes is the shared secret's size: 160 bits, the length
	// RFC 4226 recommends for HMAC-SHA1.
	totpSecretBytes = 20
	// TOTPIssuer names the dashboard in authenticator apps.
	TOTPIssuer = "Traefik Log Dashboard"
)

// totpEncoding is the base32 form authenticator apps read: RFC 4648,
// upper case, no padding.
var totpEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

// newTOTPSecret returns a random shared secret.
func newTOTPSecret() []byte {
	b := make([]byte, totpSecretBytes)
	_, _ = rand.Read(b) // crypto/rand.Read never fails
	return b
}

// totpStep is the time step t falls in.
func totpStep(t time.Time) int64 {
	return t.Unix() / int64(TOTPPeriod/time.Second)
}

// hotp is RFC 4226's HOTP value for counter, with digits digits, using
// HMAC-SHA1 and dynamic truncation.
func hotp(secret []byte, counter uint64, digits int) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], counter)
	mac := hmac.New(sha1.New, secret)
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	bin := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	mod := uint32(1)
	for range digits {
		mod *= 10
	}
	v := bin % mod
	out := make([]byte, digits)
	for i := digits - 1; i >= 0; i-- {
		out[i] = byte('0' + v%10)
		v /= 10
	}
	return string(out)
}

// totpCode is the code for one time step.
func totpCode(secret []byte, step int64) string {
	return hotp(secret, uint64(step), TOTPDigits) //nolint:gosec // steps are positive Unix times
}

// wellFormedCode reports whether code is TOTPDigits ASCII digits.
func wellFormedCode(code string) bool {
	if len(code) != TOTPDigits {
		return false
	}
	for i := range len(code) {
		if code[i] < '0' || code[i] > '9' {
			return false
		}
	}
	return true
}

// matchTOTP returns the time step, within the skew around now, whose code
// is code. Every candidate is compared in constant time, so the answer
// takes as long whichever step matches. When more than one matches, the
// latest wins, so the stored step can only move forward.
func matchTOTP(secret []byte, code string, now time.Time) (int64, bool) {
	if !wellFormedCode(code) {
		return 0, false
	}
	cur := totpStep(now)
	var found int64
	ok := 0
	for step := cur - totpSkew; step <= cur+totpSkew; step++ {
		if subtle.ConstantTimeCompare([]byte(totpCode(secret, step)), []byte(code)) == 1 {
			found, ok = step, 1
		}
	}
	return found, ok == 1
}

// otpauthURI is the key URI authenticator apps import, usually as a QR
// code: otpauth://totp/Issuer:username?secret=...&issuer=Issuer&...
func otpauthURI(username string, secret []byte) string {
	q := url.Values{}
	q.Set("secret", totpEncoding.EncodeToString(secret))
	q.Set("issuer", TOTPIssuer)
	q.Set("algorithm", "SHA1")
	q.Set("digits", "6")
	q.Set("period", "30")
	u := url.URL{Scheme: "otpauth", Host: "totp", Path: "/" + TOTPIssuer + ":" + username, RawQuery: q.Encode()}
	return u.String()
}
