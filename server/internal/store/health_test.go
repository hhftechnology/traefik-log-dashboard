package store

import (
	"errors"
	"testing"
	"time"
)

func TestWriteHealth(t *testing.T) {
	now := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	h := &WriteHealth{now: func() time.Time { return now }}
	if err := h.Err(); err != nil {
		t.Fatalf("new health = %v", err)
	}
	h.Failed(errors.New("database or disk is full"))
	if err := h.Err(); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("after a failure = %v, want ErrUnavailable", err)
	}
	now = now.Add(WriteRetryAfter - time.Second)
	if err := h.Err(); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("just before the retry time = %v, want ErrUnavailable", err)
	}
	now = now.Add(time.Second)
	if err := h.Err(); err != nil {
		t.Fatalf("at the retry time = %v, want nil", err)
	}
	h.Failed(errors.New("again"))
	h.Succeeded()
	if err := h.Err(); err != nil {
		t.Fatalf("after a successful write = %v, want nil", err)
	}
}
