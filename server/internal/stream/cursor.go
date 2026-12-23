package stream

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// cursor is a resume position. Its text form is
//
//	c1-<agentId>-g<generation>-o<offset>[-s<skip>]
//
// offset is a byte position the agent can read from, and skip the number of
// records after it the client already has. Records from the same offset of
// the same file come back in the same order, so skipping that many gives an
// exact resume. Clients never parse cursors; the format can change with the
// c prefix's version.
//
// The cursor is bound to its agent by the ID it holds. It is not signed yet:
// it only ever points into a log the caller may already read.
type cursor struct {
	agentID    string
	generation int64
	offset     int64
	skip       int64
}

const (
	cursorPrefix = "c1-"
	maxSkip      = 1 << 31
)

func (c cursor) String() string {
	s := fmt.Sprintf("%s%s-g%d-o%08d", cursorPrefix, c.agentID, c.generation, c.offset)
	if c.skip > 0 {
		s += fmt.Sprintf("-s%d", c.skip)
	}
	return s
}

var errCursor = errors.New("not a cursor of this server")

// parseCursor reads a cursor's text form. Its parts are taken from the
// right, so an agent ID with dashes cannot be confused with them.
func parseCursor(s string) (cursor, error) {
	if len(s) > 1024 || !strings.HasPrefix(s, cursorPrefix) {
		return cursor{}, errCursor
	}
	parts := strings.Split(s[len(cursorPrefix):], "-")
	var c cursor
	if last := parts[len(parts)-1]; strings.HasPrefix(last, "s") {
		n, ok := number(last[1:])
		if !ok || n < 1 || n > maxSkip {
			return cursor{}, errCursor
		}
		c.skip = n
		parts = parts[:len(parts)-1]
	}
	if len(parts) < 3 {
		return cursor{}, errCursor
	}
	off, okOff := number(strings.TrimPrefix(parts[len(parts)-1], "o"))
	gen, okGen := number(strings.TrimPrefix(parts[len(parts)-2], "g"))
	if !strings.HasPrefix(parts[len(parts)-1], "o") || !strings.HasPrefix(parts[len(parts)-2], "g") ||
		!okOff || !okGen || gen < 1 {
		return cursor{}, errCursor
	}
	c.offset, c.generation = off, gen
	c.agentID = strings.Join(parts[:len(parts)-2], "-")
	if !validID(c.agentID) {
		return cursor{}, errCursor
	}
	return c, nil
}

// number reads 1 to 18 decimal digits, so it cannot overflow int64.
func number(s string) (int64, bool) {
	if s == "" || len(s) > 18 {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil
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
