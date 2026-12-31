package routes

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/agent/pkg/logs"
)

// Stream cursors. A cursor is the base64url form of
//
//	version | issuedAt (unix seconds) | count | count x position | MAC
//
// where each position is a source ID (the first 8 bytes of the SHA-256 of
// the file's path), device, inode, generation and offset, all as varints,
// and since version 2 a mark: how many bytes before the offset it covers (0
// for no mark), then 8 bytes of their HMAC-SHA256 under the cursor key. The
// mark finds the log again after it was copied to another inode, and tells a
// file refilled under the same inode from the one read. Version 1 cursors
// are still read. Marks are left out when a cursor would grow past
// cursorMaxLen.
// The MAC is the first 16 bytes of HMAC-SHA256 under the agent's cursor key
// over the agent ID and everything before it, so a cursor from another
// agent, or one changed by hand, fails before the stream opens. Clients
// never parse cursors.
const (
	cursorVersion  = 2
	cursorNoMarks  = 1 // the version without marks
	cursorMaxLen   = 1024
	markMaxBytes   = 4096
	cursorMACBytes = 16
	// CursorKeyFile holds the agent's cursor key in its v4 state directory.
	CursorKeyFile = "cursor.key"
	cursorKeyLen  = 32
	// cursorMaxAge is how long a cursor stays usable. An older one gets
	// gap{cursor_expired} and the tail rule.
	cursorMaxAge = 7 * 24 * time.Hour
)

var errCursorInvalid = errors.New("not a cursor of this agent")

// cursorPos is one source's resume position.
type cursorPos struct {
	ID     [8]byte
	Source logs.RecordSource // Path is filled from the configured files
	Offset int64
	Mark   cursorMark
}

// cursorMark is a keyed hash of the N bytes before a position; N is 0 when
// there is none.
type cursorMark struct {
	N   int64
	Sum [8]byte
}

type streamCursor struct {
	IssuedAt  time.Time
	Positions []cursorPos
}

// sourceID derives a source's stable ID from its path.
func sourceID(path string) [8]byte {
	sum := sha256.Sum256([]byte(path))
	var id [8]byte
	copy(id[:], sum[:8])
	return id
}

// sourceIDString is the source ID as the log event's source.id.
func sourceIDString(path string) string {
	id := sourceID(path)
	return "src-" + hex.EncodeToString(id[:])
}

// cursorSigner issues and checks the cursors of one agent.
type cursorSigner struct {
	agentID string
	key     []byte
}

func (s cursorSigner) mac(payload []byte) []byte {
	m := hmac.New(sha256.New, s.key)
	m.Write([]byte("tld-stream-cursor\x00"))
	m.Write([]byte(s.agentID))
	m.Write([]byte{0})
	m.Write(payload)
	return m.Sum(nil)[:cursorMACBytes]
}

// mark covers up to the last markMaxBytes of tail, the bytes before a
// position. The key keeps a cursor from giving away anything about them.
func (s cursorSigner) mark(tail []byte) cursorMark {
	if len(tail) == 0 {
		return cursorMark{}
	}
	tail = tail[max(len(tail)-markMaxBytes, 0):]
	m := hmac.New(sha256.New, s.key)
	m.Write([]byte("tld-cursor-mark\x00"))
	m.Write(tail)
	mk := cursorMark{N: int64(len(tail))}
	copy(mk.Sum[:], m.Sum(nil))
	return mk
}

// lineMark is the mark at the end of l, over the line alone.
func (s cursorSigner) lineMark(l logs.Line) cursorMark {
	switch l.Length - int64(len(l.Text)) {
	case 1:
		return s.mark([]byte(l.Text + "\n"))
	case 2:
		return s.mark([]byte(l.Text + "\r\n"))
	}
	return cursorMark{}
}

// resumePoint is where a follower goes on from p.
func (s cursorSigner) resumePoint(p cursorPos) logs.ResumePoint {
	rp := logs.ResumePoint{Source: p.Source, Offset: p.Offset}
	if p.Mark.N > 0 {
		rp.Verify = func(f io.ReaderAt) bool {
			buf := make([]byte, p.Mark.N)
			if n, _ := f.ReadAt(buf, p.Offset-p.Mark.N); n != len(buf) {
				return false
			}
			return s.mark(buf) == p.Mark
		}
	}
	return rp
}

func (s cursorSigner) encode(c streamCursor) string {
	text := s.encodeVersion(c, cursorVersion)
	if len(text) > cursorMaxLen {
		text = s.encodeVersion(c, cursorNoMarks)
	}
	return text
}

func (s cursorSigner) encodeVersion(c streamCursor, version byte) string {
	pos := append([]cursorPos(nil), c.Positions...)
	sort.Slice(pos, func(i, j int) bool { return bytes.Compare(pos[i].ID[:], pos[j].ID[:]) < 0 })
	b := []byte{version}
	b = binary.AppendUvarint(b, uint64(c.IssuedAt.Unix())) //nolint:gosec // times after 1970
	b = binary.AppendUvarint(b, uint64(len(pos)))
	for _, p := range pos {
		b = append(b, p.ID[:]...)
		b = binary.AppendUvarint(b, p.Source.Device)
		b = binary.AppendUvarint(b, p.Source.Inode)
		b = binary.AppendUvarint(b, uint64(p.Source.Generation)) //nolint:gosec // never negative
		b = binary.AppendUvarint(b, uint64(p.Offset))            //nolint:gosec // never negative
		if version != cursorNoMarks {
			b = binary.AppendUvarint(b, uint64(p.Mark.N)) //nolint:gosec // never negative
			if p.Mark.N > 0 {
				b = append(b, p.Mark.Sum[:]...)
			}
		}
	}
	b = append(b, s.mac(b)...)
	return base64.RawURLEncoding.EncodeToString(b)
}

// decode checks a cursor's MAC and reads it. Paths are left empty.
func (s cursorSigner) decode(text string) (streamCursor, error) {
	if text == "" || len(text) > cursorMaxLen {
		return streamCursor{}, errCursorInvalid
	}
	raw, err := base64.RawURLEncoding.DecodeString(text)
	if err != nil || len(raw) < 1+cursorMACBytes || raw[0] != cursorVersion && raw[0] != cursorNoMarks {
		return streamCursor{}, errCursorInvalid
	}
	payload, sum := raw[:len(raw)-cursorMACBytes], raw[len(raw)-cursorMACBytes:]
	if !hmac.Equal(sum, s.mac(payload)) {
		return streamCursor{}, errCursorInvalid
	}
	r := bytes.NewReader(payload[1:])
	next := func() (uint64, bool) {
		v, err := binary.ReadUvarint(r)
		return v, err == nil
	}
	issued, ok1 := next()
	count, ok2 := next()
	if !ok1 || !ok2 || count > 1024 || issued > 1<<40 {
		return streamCursor{}, errCursorInvalid
	}
	c := streamCursor{IssuedAt: time.Unix(int64(issued), 0)} //nolint:gosec // bounded above
	for range count {
		var p cursorPos
		if n, _ := r.Read(p.ID[:]); n != len(p.ID) {
			return streamCursor{}, errCursorInvalid
		}
		dev, ok1 := next()
		ino, ok2 := next()
		gen, ok3 := next()
		off, ok4 := next()
		if !ok1 || !ok2 || !ok3 || !ok4 || gen < 1 || gen > 1<<62 || off > 1<<62 {
			return streamCursor{}, errCursorInvalid
		}
		p.Source = logs.RecordSource{Device: dev, Inode: ino, Generation: int64(gen)} //nolint:gosec // bounded above
		p.Offset = int64(off)                                                         //nolint:gosec // bounded above
		if raw[0] != cursorNoMarks {
			n, ok := next()
			if !ok || n > markMaxBytes || n > off {
				return streamCursor{}, errCursorInvalid
			}
			p.Mark.N = int64(n)
			if n > 0 {
				if got, _ := r.Read(p.Mark.Sum[:]); got != len(p.Mark.Sum) {
					return streamCursor{}, errCursorInvalid
				}
			}
		}
		c.Positions = append(c.Positions, p)
	}
	if r.Len() != 0 {
		return streamCursor{}, errCursorInvalid
	}
	return c, nil
}

// LoadCursorKey reads the agent's cursor key from dir, creating it on the
// first start. The key never leaves the state directory.
func LoadCursorKey(dir string) ([]byte, error) {
	path := filepath.Join(dir, CursorKeyFile)
	key, err := os.ReadFile(path)
	if err == nil {
		if len(key) != cursorKeyLen {
			return nil, fmt.Errorf("%s has %d bytes, want %d", CursorKeyFile, len(key), cursorKeyLen)
		}
		return key, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	key = make([]byte, cursorKeyLen)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	// O_EXCL: a key another process wrote first wins.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return LoadCursorKey(dir)
	}
	if err != nil {
		return nil, err
	}
	if _, err := f.Write(key); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return nil, err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return nil, err
	}
	return key, f.Close()
}
