package identity

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"strings"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// recoveryCodeBytes is each recovery code's entropy: 80 bits, written as
// 16 base32 letters and digits in four groups, such as abcd-efgh-2345-6789.
const recoveryCodeBytes = 10

// recoveryEncoding writes codes in lower case, no padding.
var recoveryEncoding = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

// newRecoveryCodes returns store.RecoveryCodeCount codes to show once and
// the hashes to store. A code is high-entropy random, so a plain SHA-256
// is enough: no password hash is needed to resist guessing.
func newRecoveryCodes() (codes, hashes []string) {
	codes = make([]string, store.RecoveryCodeCount)
	hashes = make([]string, store.RecoveryCodeCount)
	for i := range codes {
		b := make([]byte, recoveryCodeBytes)
		_, _ = rand.Read(b) // crypto/rand.Read never fails
		s := recoveryEncoding.EncodeToString(b)
		codes[i] = s[0:4] + "-" + s[4:8] + "-" + s[8:12] + "-" + s[12:16]
		hashes[i] = recoveryHash(s)
	}
	return codes, hashes
}

// normalizeRecoveryCode drops spaces and hyphens and lowers the case, so
// a code typed in groups or in capitals still matches. It reports false
// for anything that can't be a code.
func normalizeRecoveryCode(code string) (string, bool) {
	if len(code) > 64 {
		return "", false
	}
	s := strings.ToLower(strings.NewReplacer("-", "", " ", "").Replace(code))
	if len(s) != 16 {
		return "", false
	}
	if _, err := recoveryEncoding.DecodeString(s); err != nil {
		return "", false
	}
	return s, true
}

// recoveryHash is how a normalized code is stored and looked up.
func recoveryHash(normalized string) string {
	sum := sha256.Sum256([]byte(normalized))
	return hex.EncodeToString(sum[:])
}
