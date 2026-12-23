package agentclient

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestBackoff(t *testing.T) {
	for _, r := range []float64{0, 0.5, 0.999} {
		b := Backoff{Min: time.Second, Max: time.Minute, Rand: func() float64 { return r }}
		want := time.Second
		for i := 0; i < 12; i++ {
			got := b.Next()
			if want < time.Minute {
				if got < want*4/5 || got > want*6/5 {
					t.Errorf("rand %v attempt %d: wait %s, want within a fifth of %s", r, i+1, got, want)
				}
				want *= 2
				continue
			}
			// Repeated failures: never more than one attempt per minute.
			if got < time.Minute || got > time.Minute*6/5 {
				t.Errorf("rand %v attempt %d: wait %s, want 1 to 1.2 minutes", r, i+1, got)
			}
		}
		b.Reset()
		if got := b.Next(); got > time.Second*6/5 {
			t.Errorf("after Reset the wait is %s", got)
		}
	}
	var zero Backoff
	if got := zero.Next(); got < 800*time.Millisecond || got > 1200*time.Millisecond {
		t.Errorf("the zero Backoff waits %s first", got)
	}
}

func TestOpenLogStreamRequest(t *testing.T) {
	var got *http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"cursor_invalid","message":"x","requestId":"agt-1"}`))
	}))
	defer srv.Close()
	c, err := New(srv.URL, "tok", Options{})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.OpenLogStream(t.Context(), "agent-cursor", 25)
	se, ok := err.(*StatusError)
	if !ok || se.Status != http.StatusBadRequest || se.Code != "cursor_invalid" {
		t.Fatalf("err = %v, want a 400 with code cursor_invalid", err)
	}
	if got.URL.Path != "/api/v1/logs/stream" || got.URL.Query().Get("tail") != "25" ||
		got.Header.Get("Last-Event-ID") != "agent-cursor" || got.URL.Query().Has("cursor") {
		t.Errorf("request = %s %v %v", got.URL, got.URL.Query(), got.Header)
	}
}
