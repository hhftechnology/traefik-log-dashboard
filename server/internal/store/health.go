package store

import (
	"fmt"
	"sync"
	"time"
)

// WriteRetryAfter is how long readiness keeps failing after the last write
// that failed for lack of a resource, when no write has succeeded since.
const WriteRetryAfter = 30 * time.Second

// WriteHealth remembers that writes are failing because the database can't
// store anything: a full disk, an I/O error or a read-only database.
// Readiness reports that while reads go on. A successful write clears it,
// and so does WriteRetryAfter without another such failure, so a store
// that nothing writes to is offered traffic again. The zero value is
// healthy.
type WriteHealth struct {
	mu       sync.Mutex
	failedAt time.Time
	reason   error
	// now is time.Now unless a test sets it.
	now func() time.Time
}

func (h *WriteHealth) clock() time.Time {
	if h.now != nil {
		return h.now()
	}
	return time.Now()
}

// Failed records a write that failed for lack of a resource.
func (h *WriteHealth) Failed(err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.failedAt, h.reason = h.clock(), err
}

// Succeeded records a write that succeeded.
func (h *WriteHealth) Succeeded() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.failedAt, h.reason = time.Time{}, nil
}

// Err returns an error wrapping ErrUnavailable while writes are failing,
// and nil otherwise.
func (h *WriteHealth) Err() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.reason == nil || h.clock().Sub(h.failedAt) >= WriteRetryAfter {
		return nil
	}
	return fmt.Errorf("%w: writes are failing: %v", ErrUnavailable, h.reason)
}
