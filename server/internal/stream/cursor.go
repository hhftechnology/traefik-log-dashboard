package stream

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
)

// cursor is a resume position in an agent's hub: the client has every
// event of hub run epoch up to and including seq. Its text form is base64url
// of
//
//	version (1) | length of agentId (1) | agentId | epoch (8) | seq (8) | MAC (16)
//
// where MAC is the first 16 bytes of HMAC-SHA256 over the bytes before it,
// with a key the process draws at start. The agent ID is readable, so a
// cursor of another agent is refused before any check of the MAC. A cursor
// whose MAC does not verify was issued by an earlier process (or altered);
// it cannot resume and counts as expired. Clients never parse cursors.
type cursor struct {
	agentID string
	epoch   uint64
	seq     uint64
}

const (
	cursorVersion = 1
	macBytes      = 16
	maxCursorLen  = 1024
)

var errCursor = errors.New("not a cursor of this server")

// signer issues and checks cursors with one process key.
type signer struct {
	key [32]byte
}

func newSigner() *signer {
	s := &signer{}
	_, _ = rand.Read(s.key[:]) // crypto/rand.Read never fails
	return s
}

func (k *signer) mac(b []byte) []byte {
	m := hmac.New(sha256.New, k.key[:])
	m.Write(b)
	return m.Sum(nil)[:macBytes]
}

func (k *signer) encode(c cursor) string {
	b := make([]byte, 0, 2+len(c.agentID)+16+macBytes)
	b = append(b, cursorVersion, byte(len(c.agentID)))
	b = append(b, c.agentID...)
	b = binary.BigEndian.AppendUint64(b, c.epoch)
	b = binary.BigEndian.AppendUint64(b, c.seq)
	b = append(b, k.mac(b)...)
	return base64.RawURLEncoding.EncodeToString(b)
}

// decode reads a cursor and reports whether this process issued it. An
// error means the text is not a cursor at all.
func (k *signer) decode(s string) (c cursor, issued bool, err error) {
	if s == "" || len(s) > maxCursorLen {
		return cursor{}, false, errCursor
	}
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || len(b) < 2 || b[0] != cursorVersion {
		return cursor{}, false, errCursor
	}
	n := int(b[1])
	if len(b) != 2+n+16+macBytes {
		return cursor{}, false, errCursor
	}
	body := b[:2+n+16]
	c.agentID = string(b[2 : 2+n])
	if !validID(c.agentID) {
		return cursor{}, false, errCursor
	}
	c.epoch = binary.BigEndian.Uint64(b[2+n:])
	c.seq = binary.BigEndian.Uint64(b[2+n+8:])
	return c, hmac.Equal(k.mac(body), b[2+n+16:]), nil
}

// validID applies the contract's Id pattern, ^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$.
func validID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		alnum := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
		if !alnum && (i == 0 || (c != '_' && c != '-')) {
			return false
		}
	}
	return true
}
