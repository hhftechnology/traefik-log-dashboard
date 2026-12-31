package stream

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/agentclient"
)

// chanSource is an agent stream fed from a channel; a closed channel is
// the agent closing the stream.
type chanSource struct {
	ctx    context.Context
	frames <-chan agentclient.Frame
}

func (s *chanSource) Next() (agentclient.Frame, error) {
	select {
	case f, ok := <-s.frames:
		if !ok {
			return agentclient.Frame{}, io.EOF
		}
		return f, nil
	case <-s.ctx.Done():
		return agentclient.Frame{}, s.ctx.Err()
	}
}

func (s *chanSource) Close() error { return nil }

func logFrame(n int) agentclient.Frame {
	return agentclient.Frame{Event: "log", Data: agentLogData(n), ID: fmt.Sprintf("ac-%d", n), HasID: true}
}

// newTestHubs runs hubs whose agent is fed by open, and stops them when
// the test ends.
func newTestHubs(t *testing.T, o HubOptions, open opener) (*Hubs, *Agent) {
	t.Helper()
	done := make(chan struct{})
	o.Done = done
	if o.Grace == 0 {
		o.Grace = 20 * time.Millisecond
	}
	hs := NewHubs(o)
	t.Cleanup(func() {
		close(done)
		hs.Wait()
	})
	return hs, &Agent{ID: testAgent, open: open}
}

// feed returns an opener whose first stream reads frames.
func feed(frames <-chan agentclient.Frame) opener {
	return func(ctx context.Context, _ string, _ int) (frameSource, error) {
		return &chanSource{ctx: ctx, frames: frames}, nil
	}
}

func subscribe(t *testing.T, hs *Hubs, a *Agent) *Subscriber {
	t.Helper()
	s, err := hs.Subscribe(t.Context(), a, SubscribeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

// send hands one frame to the hub, failing the test if the hub stops
// taking frames.
func send(t *testing.T, frames chan<- agentclient.Frame, f agentclient.Frame) {
	t.Helper()
	select {
	case frames <- f:
	case <-time.After(5 * time.Second):
		t.Fatal("the hub stopped reading from the agent")
	}
}

// reader drains a subscriber in its own goroutine, counting log events
// and gaps.
type reader struct {
	logs, gaps atomic.Int64
	last       atomic.Uint64
	stop       chan struct{}
	done       chan struct{}
}

func startReader(s *Subscriber) *reader {
	r := &reader{stop: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer close(r.done)
		buf := make([]event, 0, batchEvents)
		for {
			select {
			case <-r.stop:
				return
			case <-s.Wake():
			}
			for {
				evs, ov := s.read(buf)
				if ov != nil {
					r.gaps.Add(1)
				}
				for i := range evs {
					if evs[i].kind == kindLog {
						r.logs.Add(1)
						r.last.Store(evs[i].seq)
					}
				}
				if ov == nil && len(evs) == 0 {
					break
				}
			}
		}
	}()
	return r
}

func (r *reader) close() {
	close(r.stop)
	<-r.done
}

func TestSlowSubscriberDoesNotStallOthers(t *testing.T) {
	checkNoGoroutineLeak(t)
	frames := make(chan agentclient.Frame)
	hs, a := newTestHubs(t, HubOptions{ReplayEvents: 512, BufferEvents: 256}, feed(frames))
	fast := subscribe(t, hs, a)
	slow := subscribe(t, hs, a)
	r := startReader(fast)
	defer r.close()

	const n = 5000
	for i := 1; i <= n; i++ {
		send(t, frames, logFrame(i))
		// Keep the fast reader within its buffer; the slow one never reads.
		for i%100 == 0 && r.logs.Load() < int64(i-100) {
			time.Sleep(time.Millisecond)
		}
	}
	waitFor(t, "the fast reader to get every record", func() bool { return r.logs.Load() == n })
	if g := r.gaps.Load(); g != 0 {
		t.Errorf("the fast reader got %d gaps", g)
	}

	evs, ov := slow.read(make([]event, 0, 16))
	if ov == nil || len(evs) != 0 || ov.slow || ov.gap.reason != "buffer_overflow" {
		t.Fatalf("the slow reader read %d events and %+v; want one buffer_overflow gap", len(evs), ov)
	}
	if want := fmt.Sprintf(`"approxCount":%d`, n); !bytes.Contains(ov.gap.body, []byte(want)) {
		t.Errorf("gap %s does not count %d skipped records", ov.gap.body, n)
	}
	// It goes on from the newest data.
	send(t, frames, logFrame(n+1))
	waitFor(t, "the record after the gap", func() bool {
		evs, _ = slow.read(make([]event, 0, 16))
		return len(evs) == 1
	})
	// A second overflow within the window ends it.
	for i := n + 2; i <= n+300; i++ {
		send(t, frames, logFrame(i))
	}
	if _, ov := slow.read(make([]event, 0, 16)); ov == nil || !ov.slow {
		t.Fatalf("second overflow = %+v, want the subscriber ended", ov)
	}
	if st := hs.Stats(); len(st) != 1 || st[0].GapsSent != 2 || st[0].Subscribers != 2 {
		t.Errorf("stats = %+v", st)
	}
}

func TestNoGoroutineLeakOnUnsubscribe(t *testing.T) {
	checkNoGoroutineLeak(t)
	frames := make(chan agentclient.Frame)
	hs, a := newTestHubs(t, HubOptions{Grace: 50 * time.Millisecond}, feed(frames))
	keep := subscribe(t, hs, a)
	send(t, frames, logFrame(1))
	before := runtime.NumGoroutine()
	for i := 0; i < 1000; i++ {
		ctx, cancel := context.WithCancel(t.Context())
		s, err := hs.Subscribe(ctx, a, SubscribeOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if i%10 == 0 {
			send(t, frames, logFrame(i+2))
		}
		s.Close()
		cancel()
	}
	after := runtime.NumGoroutine()
	t.Logf("goroutines with the hub open: %d before 1,000 subscribe and cancel cycles, %d after", before, after)
	if after > before {
		t.Errorf("goroutines grew from %d to %d", before, after)
	}
	if st := hs.Stats(); len(st) != 1 || st[0].Subscribers != 1 {
		t.Errorf("stats = %+v, want one subscriber left", st)
	}
	keep.Close()
	waitFor(t, "the hub to close after the last subscriber", func() bool { return len(hs.Stats()) == 0 })
}

func TestUpstreamReconnectBackoff(t *testing.T) {
	checkNoGoroutineLeak(t)
	var (
		mu      sync.Mutex
		times   []time.Time
		resumes []string
	)
	first := make(chan agentclient.Frame, 2)
	first <- logFrame(1)
	close(first)
	open := func(ctx context.Context, resume string, _ int) (frameSource, error) {
		mu.Lock()
		defer mu.Unlock()
		times = append(times, time.Now())
		resumes = append(resumes, resume)
		switch len(times) {
		case 1:
			return &chanSource{ctx: ctx, frames: first}, nil
		case 2, 3, 4, 5:
			return nil, fmt.Errorf("%w: refused", agentclient.ErrUnreachable)
		default:
			return &chanSource{ctx: ctx, frames: make(chan agentclient.Frame)}, nil
		}
	}
	hs, a := newTestHubs(t, HubOptions{MinBackoff: 40 * time.Millisecond, MaxBackoff: 160 * time.Millisecond,
		Rand: func() float64 { return 0.5 }}, open)
	subscribe(t, hs, a)
	waitFor(t, "six connection attempts", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(times) >= 6
	})
	mu.Lock()
	defer mu.Unlock()
	want := []time.Duration{40, 80, 160, 176, 176}
	for i, w := range want {
		got := times[i+1].Sub(times[i])
		if got < w*time.Millisecond*9/10 {
			t.Errorf("attempt %d came %s after the one before, want at least %dms", i+2, got, w)
		}
	}
	for i, r := range resumes[1:] {
		if r != "ac-1" {
			t.Errorf("attempt %d resumed from %q, want ac-1", i+2, r)
		}
	}
	if st := hs.Stats(); len(st) != 1 || st[0].Reconnects < 5 || !st[0].Connected {
		t.Errorf("stats = %+v", st)
	}
}

func TestHubEndsSubscribersOnShutdown(t *testing.T) {
	checkNoGoroutineLeak(t)
	done := make(chan struct{})
	hs := NewHubs(HubOptions{Done: done, Grace: time.Minute})
	a := &Agent{ID: testAgent, open: feed(make(chan agentclient.Frame))}
	s, err := hs.Subscribe(t.Context(), a, SubscribeOptions{Durable: true})
	if err != nil {
		t.Fatal(err)
	}
	close(done)
	<-s.Done()
	if !errors.Is(s.Err(), ErrShutdown) {
		t.Errorf("err = %v, want ErrShutdown", s.Err())
	}
	hs.Wait()
	if _, err := hs.Subscribe(t.Context(), a, SubscribeOptions{}); !errors.Is(err, ErrShutdown) {
		t.Errorf("subscribe after shutdown: %v", err)
	}
}

// TestBoundedMemoryUnderBurst sends 20,000 events a second for 10 seconds
// (1 second with -short) to one fast and one slow subscriber, and checks
// that the hub never holds more than its replay bounds.
func TestBoundedMemoryUnderBurst(t *testing.T) {
	checkNoGoroutineLeak(t)
	const rate = 20000
	dur := 10 * time.Second
	if testing.Short() {
		dur = time.Second
	}
	frames := make(chan agentclient.Frame, 256)
	o := HubOptions{}
	hs, a := newTestHubs(t, o, feed(frames))
	o.defaults()
	fast := startReader(subscribe(t, hs, a))
	defer fast.close()
	slow := subscribe(t, hs, a)

	pool := make([]agentclient.Frame, 1000)
	for i := range pool {
		pool[i] = logFrame(i + 1)
	}
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	baseHeap := ms.HeapAlloc

	stopSample := make(chan struct{})
	sampled := make(chan struct{})
	var maxHeld, maxBytes int
	var maxHeap uint64
	go func() {
		defer close(sampled)
		tick := time.NewTicker(20 * time.Millisecond)
		defer tick.Stop()
		var m runtime.MemStats
		buf := make([]event, 0, 16)
		for i := 0; ; i++ {
			select {
			case <-stopSample:
				return
			case <-tick.C:
			}
			for _, st := range hs.Stats() {
				maxHeld, maxBytes = max(maxHeld, st.HeldEvents), max(maxBytes, st.HeldBytes)
			}
			if i%5 == 0 {
				runtime.ReadMemStats(&m)
				maxHeap = max(maxHeap, m.HeapAlloc)
				_, _ = slow.read(buf) // the slow reader takes a little now and then
			}
		}
	}()

	start := time.Now()
	sent := 0
	tick := time.NewTicker(time.Millisecond)
	for time.Since(start) < dur {
		<-tick.C
		due := int(time.Since(start).Seconds()*rate) - sent
		for ; due > 0 && time.Since(start) < dur; due-- {
			send(t, frames, pool[sent%len(pool)])
			sent++
		}
	}
	tick.Stop()
	elapsed := time.Since(start)
	waitFor(t, "the fast reader to catch up", func() bool { return fast.last.Load() >= uint64(sent) }) //nolint:gosec // positive
	close(stopSample)
	<-sampled

	t.Logf("sent %d events in %s (%.0f a second)", sent, elapsed.Round(time.Millisecond), float64(sent)/elapsed.Seconds())
	t.Logf("hub held at most %d events and %d bytes (bounds %d and %d)", maxHeld, maxBytes, o.ReplayEvents, o.ReplayBytes)
	t.Logf("heap: %d bytes before, at most %d during (growth %d)", baseHeap, maxHeap, int64(maxHeap)-int64(baseHeap))                                     //nolint:gosec // sizes
	t.Logf("fast reader: %d records, %d gaps; slow reader: %d gaps", fast.logs.Load(), fast.gaps.Load(), hs.Stats()[0].GapsSent-uint64(fast.gaps.Load())) //nolint:gosec // counts
	if maxHeld > o.ReplayEvents || maxBytes > o.ReplayBytes {
		t.Errorf("the hub held %d events, %d bytes; bounds %d, %d", maxHeld, maxBytes, o.ReplayEvents, o.ReplayBytes)
	}
	if growth := int64(maxHeap) - int64(baseHeap); growth > 64<<20 { //nolint:gosec // sizes
		t.Errorf("the heap grew by %d bytes", growth)
	}
}

// TestStarterReadsEventsBeforeItJoins: the subscriber that started a hub
// reads every event, even those the agent connection stored before the
// subscriber was registered. Its subscription began before the hub did.
func TestStarterReadsEventsBeforeItJoins(t *testing.T) {
	for _, durable := range []bool{false, true} {
		t.Run(fmt.Sprintf("durable=%v", durable), func(t *testing.T) {
			frames := make(chan agentclient.Frame, 8)
			hs, a := newTestHubs(t, HubOptions{}, feed(frames))
			for n := 1; n <= 5; n++ {
				frames <- logFrame(n)
			}
			hs.mu.Lock()
			h := hs.start(a, "")
			deadline := time.Now().Add(5 * time.Second)
			for {
				h.mu.Lock()
				held := h.last
				h.mu.Unlock()
				if held >= 5 || time.Now().After(deadline) {
					break
				}
				time.Sleep(time.Millisecond)
			}
			s := h.add(SubscribeOptions{Durable: durable}, true)
			hs.mu.Unlock()
			t.Cleanup(s.Close)
			evs, ov := s.read(make([]event, 0, 16))
			if ov != nil {
				t.Fatalf("overflow: %+v", ov)
			}
			var logs int
			for _, ev := range evs {
				if ev.kind == kindLog {
					logs++
				}
			}
			if logs != 5 {
				t.Fatalf("read %d of the 5 log events stored before the starter joined", logs)
			}
		})
	}
}
