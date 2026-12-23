package agentclient

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"
)

// fixtureBody returns the event stream body of an api/fixtures/stream file.
func fixtureBody(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "api", "fixtures", "stream", name))
	if err != nil {
		t.Fatal(err)
	}
	_, body, ok := bytes.Cut(raw, []byte("\n\n"))
	if !ok {
		t.Fatalf("%s has no blank line after the head", name)
	}
	return body
}

func decodeAll(t *testing.T, d *Decoder) []Frame {
	t.Helper()
	var out []Frame
	for {
		f, err := d.Next()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, f)
	}
}

func TestDecoderReadsTheContractFixtures(t *testing.T) {
	body := fixtureBody(t, "valid-split-frames.sse")
	whole := decodeAll(t, NewDecoder(bytes.NewReader(body), 0, 0))
	if len(whole) < 3 {
		t.Fatalf("got %d frames, want at least 3", len(whole))
	}
	if f := whole[1]; f.Event != "log" || f.ID != "c1-agt-fixture-1-g1-o00000412" || !strings.HasPrefix(f.Data, `{"seq":2`) {
		t.Errorf("second frame = %+v", f)
	}
	// Split at every byte, the frames are the same.
	one := decodeAll(t, NewDecoder(iotest.OneByteReader(bytes.NewReader(body)), 0, 0))
	if len(one) != len(whole) {
		t.Fatalf("one byte at a time: %d frames, want %d", len(one), len(whole))
	}
	for i := range one {
		if one[i] != whole[i] {
			t.Errorf("frame %d differs: %+v vs %+v", i, one[i], whole[i])
		}
	}
	// CRLF line endings read the same.
	crlf := bytes.ReplaceAll(body, []byte("\n"), []byte("\r\n"))
	if got := decodeAll(t, NewDecoder(bytes.NewReader(crlf), 0, 0)); len(got) != len(whole) || got[0] != whole[0] {
		t.Errorf("CRLF: %d frames, first %+v", len(got), got[0])
	}
}

func TestDecoderComments(t *testing.T) {
	in := ": stream opened\n\n:ping\n\nevent: log\ndata: a\ndata: b\n\n"
	d := NewDecoder(strings.NewReader(in), 0, 0)
	d.KeepComments = true
	frames := decodeAll(t, d)
	if len(frames) != 3 || !frames[0].IsComment() || frames[0].Comment != "stream opened" || frames[1].Comment != "ping" {
		t.Fatalf("frames = %+v", frames)
	}
	if f := frames[2]; f.IsComment() || f.Data != "a\nb" || f.Event != "log" || f.HasID {
		t.Errorf("event = %+v", f)
	}
	if got := decodeAll(t, NewDecoder(strings.NewReader(in), 0, 0)); len(got) != 1 {
		t.Errorf("comments not dropped by default: %+v", got)
	}
}

func TestDecoderEdges(t *testing.T) {
	t.Run("unfinished frame", func(t *testing.T) {
		_, err := NewDecoder(strings.NewReader("event: log\ndata: x\n"), 0, 0).Next()
		if !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("err = %v, want unexpected EOF", err)
		}
	})
	t.Run("unknown fields and id-only frames", func(t *testing.T) {
		got := decodeAll(t, NewDecoder(strings.NewReader("retry: 10\nfoo: bar\n\nid: 5\n\nnoColon\ndata\n\n"), 0, 0))
		if len(got) != 1 || got[0].Data != "" || got[0].Event != "" {
			t.Fatalf("frames = %+v", got)
		}
	})
	t.Run("line limit", func(t *testing.T) {
		_, err := NewDecoder(strings.NewReader("data: "+strings.Repeat("x", 100)+"\n\n"), 50, 0).Next()
		if !errors.Is(err, ErrLineTooLong) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("frame limit", func(t *testing.T) {
		in := strings.Repeat("data: "+strings.Repeat("x", 40)+"\n", 5) + "\n"
		_, err := NewDecoder(strings.NewReader(in), 0, 100).Next()
		if !errors.Is(err, ErrFrameTooLarge) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("line longer than the read buffer", func(t *testing.T) {
		long := strings.Repeat("y", 200<<10)
		got := decodeAll(t, NewDecoder(strings.NewReader("data: "+long+"\n\n"), 0, 0))
		if len(got) != 1 || got[0].Data != long {
			t.Fatal("long line not read whole")
		}
	})
}

func TestNewRejectsUnsafeURLs(t *testing.T) {
	for _, u := range []string{"", "agent:5000", "ftp://agent", "http://user:pass@agent", "http://agent/?token=x", "http://agent/#f", "http://"} {
		if _, err := New(u, "t", Options{}); err == nil {
			t.Errorf("New(%q) accepted", u)
		}
	}
	if _, err := New("https://agent.example.com:5000/base/", "t", Options{}); err != nil {
		t.Errorf("a plain https URL was refused: %v", err)
	}
}

func TestStreamAccessLogsRequest(t *testing.T) {
	type seen struct{ path, query, auth, accept string }
	got := make(chan seen, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got <- seen{r.URL.Path, r.URL.RawQuery, r.Header.Get("X-Agent-Token") + "|" + r.Header.Get("Authorization"), r.Header.Get("Accept")}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, ": stream-start\n\nevent: log\ndata: {}\n\nevent: cursor\ndata: {\"position\":9}\n\n")
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL+"/base/", "secret", Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.CloseIdleConnections)
	s, err := c.StreamAccessLogs(t.Context(), 1234)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if r := <-got; r.path != "/base/api/logs/stream" || r.query != "position=1234" || r.auth != "secret|" || r.accept != "text/event-stream" {
		t.Errorf("request = %+v", r)
	}
	for _, want := range []string{"log", "cursor"} {
		f, err := s.Next()
		if err != nil || f.Event != want {
			t.Fatalf("Next = %+v, %v; want %s", f, err, want)
		}
	}
	if _, err := s.Next(); !errors.Is(err, io.EOF) {
		t.Errorf("end of stream: %v, want EOF", err)
	}
	if err := s.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Errorf("second Close: %v", err)
	}

	// No token, no header.
	c2, _ := New(srv.URL, "", Options{})
	t.Cleanup(c2.CloseIdleConnections)
	s2, err := c2.StreamAccessLogs(t.Context(), FromEnd)
	if err != nil {
		t.Fatal(err)
	}
	_ = s2.Close()
	if r := <-got; r.auth != "|" || r.query != "position=-1" {
		t.Errorf("request without a token = %+v", r)
	}
}

func TestStreamAccessLogsErrors(t *testing.T) {
	t.Run("status", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "too many streaming clients", http.StatusServiceUnavailable)
		}))
		t.Cleanup(srv.Close)
		c, _ := New(srv.URL, "secret", Options{})
		t.Cleanup(c.CloseIdleConnections)
		_, err := c.StreamAccessLogs(t.Context(), FromEnd)
		var se *StatusError
		if !errors.As(err, &se) || se.Status != http.StatusServiceUnavailable {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("redirect is not followed", func(t *testing.T) {
		var hits atomic.Int64
		target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
		t.Cleanup(target.Close)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target.URL+"/elsewhere", http.StatusFound)
		}))
		t.Cleanup(srv.Close)
		c, _ := New(srv.URL, "secret", Options{})
		t.Cleanup(c.CloseIdleConnections)
		_, err := c.StreamAccessLogs(t.Context(), FromEnd)
		var se *StatusError
		if !errors.As(err, &se) || se.Status != http.StatusFound || hits.Load() != 0 {
			t.Fatalf("err = %v, hits %d", err, hits.Load())
		}
	})
	t.Run("not an event stream", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, "{}")
		}))
		t.Cleanup(srv.Close)
		c, _ := New(srv.URL, "secret", Options{})
		t.Cleanup(c.CloseIdleConnections)
		if _, err := c.StreamAccessLogs(t.Context(), FromEnd); !errors.Is(err, ErrIncompatible) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("unreachable, token not in the error", func(t *testing.T) {
		srv := httptest.NewServer(http.NotFoundHandler())
		addr := srv.URL
		srv.Close()
		c, _ := New(addr, "secret-token-value", Options{ConnectTimeout: time.Second})
		t.Cleanup(c.CloseIdleConnections)
		_, err := c.StreamAccessLogs(t.Context(), FromEnd)
		if !errors.Is(err, ErrUnreachable) || strings.Contains(err.Error(), "secret-token-value") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("caller cancels before the answer", func(t *testing.T) {
		release := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
		t.Cleanup(func() { close(release); srv.Close() })
		c, _ := New(srv.URL, "secret", Options{})
		t.Cleanup(c.CloseIdleConnections)
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()
		if _, err := c.StreamAccessLogs(ctx, FromEnd); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want the context's error", err)
		}
	})
	t.Run("no headers within the connect timeout", func(t *testing.T) {
		release := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
		t.Cleanup(func() { close(release); srv.Close() })
		c, _ := New(srv.URL, "secret", Options{ConnectTimeout: 100 * time.Millisecond})
		t.Cleanup(c.CloseIdleConnections)
		if _, err := c.StreamAccessLogs(t.Context(), FromEnd); !errors.Is(err, ErrUnreachable) {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestStreamIdleTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		// Keep-alive comments hold the stream open; then silence.
		for range 3 {
			time.Sleep(60 * time.Millisecond)
			_, _ = io.WriteString(w, ": keep-alive\n\n")
			w.(http.Flusher).Flush()
		}
		<-r.Context().Done()
	}))
	t.Cleanup(func() { srv.CloseClientConnections(); srv.Close() })
	c, _ := New(srv.URL, "secret", Options{IdleTimeout: 150 * time.Millisecond})
	t.Cleanup(c.CloseIdleConnections)
	s, err := c.StreamAccessLogs(t.Context(), FromEnd)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	start := time.Now()
	if _, err := s.Next(); !errors.Is(err, ErrIdleTimeout) {
		t.Fatalf("err = %v, want idle timeout", err)
	}
	if took := time.Since(start); took < 300*time.Millisecond {
		t.Errorf("idle after %s; the keep-alives should have held it open", took)
	}
}

func TestStreamCloseUnblocksNext(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	t.Cleanup(func() { srv.CloseClientConnections(); srv.Close() })
	c, _ := New(srv.URL, "secret", Options{})
	t.Cleanup(c.CloseIdleConnections)
	s, err := c.StreamAccessLogs(t.Context(), FromEnd)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := s.Next()
		done <- err
	}()
	time.Sleep(20 * time.Millisecond)
	_ = s.Close()
	select {
	case err := <-done:
		if err == nil {
			t.Error("Next returned a frame after Close")
		}
	case <-time.After(time.Second):
		t.Fatal("Close did not unblock Next")
	}
}
