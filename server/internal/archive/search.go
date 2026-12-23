package archive

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// Search bounds.
const (
	// QueryTimeout bounds one search or one export page.
	QueryTimeout = 10 * time.Second
	// MaxPage is the most records one page holds; DefaultPage when the
	// request names none.
	MaxPage     = 1000
	DefaultPage = 100
	// ExportCap is the most records one export holds.
	ExportCap = 100_000
)

// ErrCursor means a cursor this search did not issue: another agent,
// other filters, a forged or damaged one, or one from before a restart.
var ErrCursor = errors.New("archive: cursor is not one this search issued")

// Cursors are signed with a key made at start, so a cursor binds the
// agent, the filters and the position, and nobody can forge one. A
// restart makes old cursors invalid; the client starts again from the
// first page.
type cursorKey [32]byte

// processKey signs cursors of a service that was not started (tests).
var processKey = newCursorKey()

func newCursorKey() cursorKey {
	var k cursorKey
	_, _ = rand.Read(k[:])
	return k
}

// FilterKey identifies a search's filters, for its cursors: the same
// filters give the same key. Pass the interval only as the request named
// it (zero when it used a default), so a later page whose default "to"
// moved still matches.
func FilterKey(q store.ArchiveQuery) string {
	parts := []string{
		strconv.FormatInt(q.From.UnixMilli(), 10), strconv.FormatInt(q.To.UnixMilli(), 10),
		strconv.FormatInt(q.StatusMin, 10), strconv.FormatInt(q.StatusMax, 10),
		q.Method, q.Host, q.Service, q.Router, q.ClientIP, q.PathPrefix,
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return string(sum[:16])
}

const cursorPrefix = "a1"

// Cursor returns the cursor that continues a search of the agent with
// filters filterKey (FilterKey) after last.
func (s *Service) Cursor(agentID, filterKey string, last store.ArchiveRecord) string {
	var pos [16]byte
	binary.BigEndian.PutUint64(pos[:8], uint64(last.Time.UnixMilli()))
	binary.BigEndian.PutUint64(pos[8:], uint64(last.ID))
	mac := s.mac(agentID, filterKey, pos[:])
	return cursorPrefix + base64.RawURLEncoding.EncodeToString(append(pos[:], mac...))
}

// ParseCursor reads a cursor for q, with filters filterKey, and sets q's
// position from it.
func (s *Service) ParseCursor(c, filterKey string, q *store.ArchiveQuery) error {
	rest, ok := strings.CutPrefix(c, cursorPrefix)
	if !ok {
		return ErrCursor
	}
	raw, err := base64.RawURLEncoding.DecodeString(rest)
	if err != nil || len(raw) != 16+16 {
		return ErrCursor
	}
	pos, mac := raw[:16], raw[16:]
	if !hmac.Equal(mac, s.mac(q.AgentID, filterKey, pos)) {
		return ErrCursor
	}
	q.HasBefore = true
	q.BeforeTime = time.UnixMilli(int64(binary.BigEndian.Uint64(pos[:8]))).UTC()
	q.BeforeID = int64(binary.BigEndian.Uint64(pos[8:]))
	return nil
}

func (s *Service) mac(agentID, filterKey string, pos []byte) []byte {
	key := &processKey
	if s.key != nil {
		key = s.key
	}
	h := hmac.New(sha256.New, key[:])
	h.Write([]byte("archive\x00" + agentID + "\x00" + filterKey + "\x00"))
	h.Write(pos)
	return h.Sum(nil)[:16]
}

// Search returns one page of q and whether more follow, within
// QueryTimeout.
func (s *Service) Search(ctx context.Context, q store.ArchiveQuery) ([]store.ArchiveRecord, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, QueryTimeout)
	defer cancel()
	limit := q.Limit
	q.Limit = limit + 1
	recs, err := s.Store.Search(ctx, q)
	if err != nil {
		return nil, false, err
	}
	if len(recs) > limit {
		return recs[:limit], true, nil
	}
	return recs, false, nil
}

// Range returns the time range the archive can search for an agent.
func (s *Service) Range(ctx context.Context, agentID string) (oldest, newest time.Time, ok bool, err error) {
	return s.Store.Range(ctx, agentID)
}

// Count returns how many records q matches, counting no further than
// upTo, within QueryTimeout.
func (s *Service) Count(ctx context.Context, q store.ArchiveQuery, upTo int) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, QueryTimeout)
	defer cancel()
	return s.Store.Count(ctx, q, upTo)
}

// FixedFields names the values the environment sets.
func (s *Service) FixedFields() []string { return s.Settings.FixedFields() }
