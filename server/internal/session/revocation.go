package session

import (
	"sync"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/auth"
)

// EventKind names what ended a caller's access.
type EventKind string

// Revocation events. The role and permission work (T09.6) adds
// grant_removed.
const (
	SessionRevoked EventKind = "session_revoked"
	TokenRevoked   EventKind = "token_revoked"
	UserDisabled   EventKind = "user_disabled"
)

// Event is one revocation.
type Event struct {
	Kind   EventKind
	UserID string
	// SessionID names one session for SessionRevoked; empty means every
	// session of UserID except KeepSessionID.
	SessionID     string
	KeepSessionID string
	// TokenID names one token for TokenRevoked; empty means every token
	// of UserID.
	TokenID string
}

// ends reports whether e takes away the access p was granted.
func (e Event) ends(p auth.Principal) bool {
	switch e.Kind {
	case UserDisabled:
		return p.ID == e.UserID
	case SessionRevoked:
		if p.SessionID == "" {
			return false
		}
		if e.SessionID != "" {
			return p.SessionID == e.SessionID
		}
		return p.ID == e.UserID && p.SessionID != e.KeepSessionID
	case TokenRevoked:
		if p.TokenID == "" {
			return false
		}
		if e.TokenID != "" {
			return p.TokenID == e.TokenID
		}
		return p.ID == e.UserID
	}
	return false
}

// Bus carries revocations, within this process, to the streams that must
// end. A stream that misses one (it ran in another process, such as the
// admin command) still ends at its next periodic re-check. A nil *Bus
// publishes nothing and never fires.
type Bus struct {
	mu       sync.Mutex
	watchers map[*watcher]struct{}
}

type watcher struct {
	p    auth.Principal
	ch   chan struct{}
	once sync.Once
}

func (w *watcher) fire() { w.once.Do(func() { close(w.ch) }) }

// NewBus returns an empty bus.
func NewBus() *Bus { return &Bus{watchers: map[*watcher]struct{}{}} }

// Watch returns a channel that closes when an event ends p's access, and
// a function that stops watching. Call stop when the stream ends.
func (b *Bus) Watch(p auth.Principal) (fired <-chan struct{}, stop func()) {
	if b == nil {
		return nil, func() {}
	}
	w := &watcher{p: p, ch: make(chan struct{})}
	b.mu.Lock()
	b.watchers[w] = struct{}{}
	b.mu.Unlock()
	return w.ch, func() {
		b.mu.Lock()
		delete(b.watchers, w)
		b.mu.Unlock()
	}
}

// Publish ends every watched stream the event applies to.
func (b *Bus) Publish(e Event) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for w := range b.watchers {
		if e.ends(w.p) {
			w.fire()
			delete(b.watchers, w)
		}
	}
}

// Watching returns how many streams are watching, for tests and
// diagnostics.
func (b *Bus) Watching() int {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.watchers)
}
