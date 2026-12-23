// Package identity holds the dashboard's local accounts: the one-time
// enrollment of the first administrator, the password hasher and policy,
// sign-in, and the account operations of users and administrators.
package identity

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"runtime"
	"strings"

	"golang.org/x/crypto/argon2"
)

// PasswordHasher turns a password into a self-describing encoded hash and
// checks a password against one. Implementations must be safe for
// concurrent use.
type PasswordHasher interface {
	Hash(password string) (string, error)
	Verify(encoded, password string) (bool, error)
}

// Rehasher is a PasswordHasher that can tell when a stored hash was made
// with other settings than it uses now. Sign-in rehashes such a password
// once it has checked it.
type Rehasher interface {
	NeedsRehash(encoded string) bool
}

// MaxPasswordBytes is the longest password the hasher accepts. Longer
// input is refused before any hashing, so it can't be used to make the
// server work harder.
const MaxPasswordBytes = 1024

// ErrPasswordTooLong means a password is over MaxPasswordBytes.
var ErrPasswordTooLong = errors.New("identity: password is too long")

// Argon2id hashes with argon2id. Memory is in KiB. At most cap(sem)
// hashes run at once; a nil sem leaves them unbounded.
type Argon2id struct {
	Memory  uint32
	Time    uint32
	Threads uint8
	SaltLen uint32
	KeyLen  uint32
	sem     chan struct{}
}

// maxConcurrentHashes bounds the memory hashing can take: each hash holds
// Memory KiB (19 MiB) while it runs.
func maxConcurrentHashes() int { return min(max(runtime.GOMAXPROCS(0), 2), 4) }

// NewArgon2id returns the OWASP Password Storage Cheat Sheet's minimum
// configuration: 19 MiB of memory, 2 iterations, 1 thread, a 16-byte salt
// and a 32-byte key, with at most 2 to 4 hashes running at once.
func NewArgon2id() Argon2id {
	return Argon2id{Memory: 19 * 1024, Time: 2, Threads: 1, SaltLen: 16, KeyLen: 32,
		sem: make(chan struct{}, maxConcurrentHashes())}
}

var b64 = base64.RawStdEncoding

func (a Argon2id) key(password string, salt []byte, t, m uint32, p uint8, n uint32) []byte {
	if a.sem != nil {
		a.sem <- struct{}{}
		defer func() { <-a.sem }()
	}
	return argon2.IDKey([]byte(password), salt, t, m, p, n)
}

// Hash returns the PHC string $argon2id$v=19$m=..,t=..,p=..$salt$key.
func (a Argon2id) Hash(password string) (string, error) {
	if len(password) > MaxPasswordBytes {
		return "", ErrPasswordTooLong
	}
	salt := make([]byte, a.SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := a.key(password, salt, a.Time, a.Memory, a.Threads, a.KeyLen)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, a.Memory, a.Time, a.Threads, b64.EncodeToString(salt), b64.EncodeToString(key)), nil
}

// errBadHash means an encoded hash is not one Argon2id wrote.
var errBadHash = errors.New("identity: not an argon2id hash")

// phc is a parsed PHC string.
type phc struct {
	m, t      uint32
	p         uint8
	salt, key []byte
}

func parsePHC(encoded string) (phc, error) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return phc{}, errBadHash
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return phc{}, errBadHash
	}
	var h phc
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &h.m, &h.t, &h.p); err != nil || h.m == 0 || h.t == 0 || h.p == 0 {
		return phc{}, errBadHash
	}
	var err error
	if h.salt, err = b64.DecodeString(parts[4]); err != nil {
		return phc{}, errBadHash
	}
	if h.key, err = b64.DecodeString(parts[5]); err != nil || len(h.key) == 0 {
		return phc{}, errBadHash
	}
	return h, nil
}

// Verify reports whether password matches encoded, using the parameters
// stored in encoded so hashes made with older settings still verify. A
// password over MaxPasswordBytes never matches.
func (a Argon2id) Verify(encoded, password string) (bool, error) {
	h, err := parsePHC(encoded)
	if err != nil {
		return false, err
	}
	if len(password) > MaxPasswordBytes {
		return false, nil
	}
	got := a.key(password, h.salt, h.t, h.m, h.p, uint32(len(h.key))) //nolint:gosec // len(h.key) is a decoded key length
	return subtle.ConstantTimeCompare(got, h.key) == 1, nil
}

// NeedsRehash reports whether encoded was made with other parameters than
// a's, or is not an argon2id hash at all.
func (a Argon2id) NeedsRehash(encoded string) bool {
	h, err := parsePHC(encoded)
	return err != nil || h.m != a.Memory || h.t != a.Time || h.p != a.Threads ||
		len(h.salt) != int(a.SaltLen) || len(h.key) != int(a.KeyLen)
}
