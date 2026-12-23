package identity

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// SecretKeyFileName is the generated key's file in the v4 state
// directory, used when no key file is configured.
const SecretKeyFileName = "secret.key"

const secretKeyBytes = 32 // AES-256

// ErrNoSecretKey means the key that encrypts authenticator secrets is
// not loaded, so no secret can be stored or read.
var ErrNoSecretKey = errors.New("identity: the secret key is not available")

// SecretKey encrypts authenticator secrets at rest with AES-256-GCM. The
// key lives in a file outside the database; the database keeps only its
// ID, so a copy of the database alone can't recover any secret.
type SecretKey struct {
	id   string
	aead cipher.AEAD
}

// ParseSecretKey reads a key file's contents: base64 (standard or URL
// alphabet, padded or not) of exactly 32 bytes, with surrounding
// whitespace ignored. The error never holds any part of the key.
func ParseSecretKey(b []byte) (*SecretKey, error) {
	text := strings.TrimSpace(string(b))
	var raw []byte
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if v, err := enc.DecodeString(text); err == nil {
			raw = v
			break
		}
	}
	if len(raw) != secretKeyBytes {
		return nil, fmt.Errorf("identity: a secret key file must hold base64 of %d random bytes", secretKeyBytes)
	}
	return newSecretKey(raw)
}

func newSecretKey(raw []byte) (*SecretKey, error) {
	block, err := aes.NewCipher(raw)
	if err != nil {
		return nil, fmt.Errorf("identity: secret key: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("identity: secret key: %w", err)
	}
	// The ID is a hash of the key under a fixed label: it tells keys
	// apart without saying anything about the key itself.
	sum := sha256.Sum256(append([]byte("traefik-log-dashboard secret key id\x00"), raw...))
	return &SecretKey{id: "k1-" + hex.EncodeToString(sum[:8]), aead: aead}, nil
}

// ID names the key in the database, so a rotated key is noticed.
func (k *SecretKey) ID() string { return k.id }

// Seal encrypts plaintext, bound to aad (the user ID), so a ciphertext
// copied to another user's row doesn't open.
func (k *SecretKey) Seal(plaintext []byte, aad string) string {
	nonce := make([]byte, k.aead.NonceSize())
	_, _ = rand.Read(nonce) // crypto/rand.Read never fails
	return base64.RawURLEncoding.EncodeToString(k.aead.Seal(nonce, nonce, plaintext, []byte(aad)))
}

// Open decrypts a ciphertext Seal made with the same key and aad.
func (k *SecretKey) Open(ciphertext, aad string) ([]byte, error) {
	b, err := base64.RawURLEncoding.DecodeString(ciphertext)
	if err != nil || len(b) < k.aead.NonceSize() {
		return nil, errors.New("identity: the stored secret is damaged")
	}
	n := k.aead.NonceSize()
	out, err := k.aead.Open(nil, b[:n], b[n:], []byte(aad))
	if err != nil {
		return nil, errors.New("identity: the stored secret does not open with this key")
	}
	return out, nil
}

// SecretKeySource says where the key comes from.
type SecretKeySource struct {
	// File is a key file the operator supplies (DASHBOARD_SECRET_KEY_FILE);
	// "" means the generated one in StateDir.
	File     string
	StateDir string
	// MayGenerate allows creating the key in StateDir when it is missing.
	// The caller sets it only when no secret is stored yet: a new key
	// would make every stored secret unreadable.
	MayGenerate bool
}

// LoadSecretKey reads the configured key file, or the generated key in
// the state directory, creating that one with mode 0600 when allowed. The
// error never holds any part of the key.
func LoadSecretKey(src SecretKeySource) (*SecretKey, error) {
	if src.File != "" {
		b, err := os.ReadFile(src.File)
		if err != nil {
			return nil, fmt.Errorf("identity: read the secret key file: %w", errors.Unwrap(err))
		}
		return ParseSecretKey(b)
	}
	if src.StateDir == "" {
		return nil, ErrNoSecretKey
	}
	path := filepath.Join(src.StateDir, SecretKeyFileName)
	b, err := os.ReadFile(path)
	switch {
	case err == nil:
		return ParseSecretKey(b)
	case !errors.Is(err, fs.ErrNotExist):
		return nil, fmt.Errorf("identity: read the secret key: %w", errors.Unwrap(err))
	case !src.MayGenerate:
		return nil, fmt.Errorf("%w: %s is missing and authenticator secrets are stored", ErrNoSecretKey, SecretKeyFileName)
	}
	return generateSecretKey(path)
}

// generateSecretKey writes a new random key to path, which must not
// exist yet, and syncs it before it is used.
func generateSecretKey(path string) (*SecretKey, error) {
	raw := make([]byte, secretKeyBytes)
	_, _ = rand.Read(raw) // crypto/rand.Read never fails
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, fmt.Errorf("identity: create the secret key: %w", errors.Unwrap(err))
	}
	_, werr := f.WriteString(base64.StdEncoding.EncodeToString(raw) + "\n")
	serr := f.Sync()
	cerr := f.Close()
	if err := errors.Join(werr, serr, cerr); err != nil {
		_ = os.Remove(path)
		return nil, fmt.Errorf("identity: write the secret key: %w", err)
	}
	if d, err := os.Open(filepath.Dir(path)); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return newSecretKey(raw)
}
