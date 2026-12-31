package identity

import "time"

// TOTPCodeAt is the authenticator code for the secret at t, for tests
// that act as the authenticator app.
func TOTPCodeAt(secret []byte, t time.Time) string { return totpCode(secret, totpStep(t)) }

// DecodeTOTPSecret reads the base32 secret an enrollment returns.
func DecodeTOTPSecret(s string) ([]byte, error) { return totpEncoding.DecodeString(s) }
