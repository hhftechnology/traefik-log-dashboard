package stream

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/agentclient"
)

// readAll reads a subscriber's items until want records arrived.
func readAll(t *testing.T, s *Subscriber, want int) []Item {
	t.Helper()
	var out []Item
	buf := make([]Item, 64)
	deadline := time.After(5 * time.Second)
	records := 0
	for records < want {
		for _, it := range s.ReadItems(buf) {
			if it.Kind == ItemRecord {
				records++
			}
			out = append(out, it)
		}
		if records >= want {
			break
		}
		select {
		case <-s.Wake():
		case <-deadline:
			t.Fatalf("read %d of %d records: %+v", records, want, out)
		}
	}
	return out
}

func records(items []Item) []Item {
	var out []Item
	for _, it := range items {
		if it.Kind == ItemRecord {
			out = append(out, it)
		}
	}
	return out
}

// A durable reader that starts the hub opens the agent's stream after its
// agent cursor; on a running hub it starts after the held event with that
// cursor, or at the oldest held event with a cursor_expired gap.
func TestDurableResumeFromAgentCursor(t *testing.T) {
	frames := make(chan agentclient.Frame, 16)
	var mu sync.Mutex
	var resumes []string
	open := func(ctx context.Context, resume string, _ int) (frameSource, error) {
		mu.Lock()
		resumes = append(resumes, resume)
		mu.Unlock()
		return &chanSource{ctx: ctx, frames: frames}, nil
	}
	hs, a := newTestHubs(t, HubOptions{}, open)
	d, err := hs.Subscribe(t.Context(), a, SubscribeOptions{Durable: true, AgentCursor: "ac-7"})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for n := 8; n <= 10; n++ {
		send(t, frames, logFrame(n))
	}
	got := records(readAll(t, d, 3))
	if got[0].AgentCursor != "ac-8" || got[0].Source.ID == "" || got[0].Offset < 0 || len(got[0].Record) == 0 || got[0].Record[0] != '{' {
		t.Fatalf("first record = %+v", got[0])
	}
	// The record's own time reaches the reader, so ingestion can date a
	// gap by the records around it.
	if want, _ := time.Parse(time.RFC3339Nano, recordTime(8)); !got[0].At.Equal(want) {
		t.Fatalf("record time = %v, want %v", got[0].At, want)
	}
	mu.Lock()
	if len(resumes) != 1 || resumes[0] != "ac-7" {
		t.Fatalf("hub opened the agent stream after %q, want ac-7", resumes)
	}
	mu.Unlock()

	// The hub runs; a second durable reader finds ac-8 among held events.
	d2, err := hs.Subscribe(t.Context(), a, SubscribeOptions{Durable: true, AgentCursor: "ac-8"})
	if err != nil {
		t.Fatal(err)
	}
	defer d2.Close()
	if got := records(readAll(t, d2, 2)); got[0].AgentCursor != "ac-9" || got[1].AgentCursor != "ac-10" {
		t.Fatalf("resumed records = %+v", got)
	}
	// A cursor the hub no longer holds: gap first, then everything held.
	d3, err := hs.Subscribe(t.Context(), a, SubscribeOptions{Durable: true, AgentCursor: "ac-2"})
	if err != nil {
		t.Fatal(err)
	}
	defer d3.Close()
	items := readAll(t, d3, 3)
	if items[0].Kind != ItemGap || items[0].GapReason != "cursor_expired" {
		t.Fatalf("first item = %+v, want a cursor_expired gap", items[0])
	}
	if got := records(items); got[0].AgentCursor != "ac-8" {
		t.Fatalf("records after the gap start at %q, want ac-8", got[0].AgentCursor)
	}
	// A durable reader with no position takes everything held.
	d4, err := hs.Subscribe(t.Context(), a, SubscribeOptions{Durable: true})
	if err != nil {
		t.Fatal(err)
	}
	defer d4.Close()
	if got := records(readAll(t, d4, 3)); got[0].AgentCursor != "ac-8" {
		t.Fatalf("records start at %q, want ac-8", got[0].AgentCursor)
	}
}

// A durable reader that falls behind gets a buffer_overflow gap and is
// never ended for being slow.
func TestDurableOverflowIsAGap(t *testing.T) {
	frames := make(chan agentclient.Frame, 64)
	hs, a := newTestHubs(t, HubOptions{ReplayEvents: 8, BufferEvents: 4}, feed(frames))
	d, err := hs.Subscribe(t.Context(), a, SubscribeOptions{Durable: true})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	buf := make([]Item, 16)
	for round := range 3 {
		gaps := hubGaps(hs)
		// Past its own buffer (4) a durable reader keeps its place; only
		// records the replay window (8) no longer holds are skipped.
		for n := 1; n <= 6; n++ {
			send(t, frames, logFrame(round*100+n))
		}
		for i := 0; i < 400 && !fellBehind(hs, gaps, 5); i++ {
			time.Sleep(5 * time.Millisecond)
		}
		for _, it := range d.ReadItems(buf) {
			if it.Kind == ItemGap {
				t.Fatalf("round %d: gap %+v with 6 unread records in a window of 8", round, it)
			}
		}
		gaps = hubGaps(hs)
		for n := 11; n <= 22; n++ {
			send(t, frames, logFrame(round*100+n))
		}
		// Read only once the hub holds the round's frames past the
		// window; reading while it still takes them in lets the reader
		// keep up, and then there is no overflow to report.
		for i := 0; i < 400 && !fellBehind(hs, gaps, 8); i++ {
			time.Sleep(5 * time.Millisecond)
		}
		// Read until the gap and the round's last record have both come,
		// so the next round starts with nothing unread.
		last := fmt.Sprintf("ac-%d", round*100+22)
		lastAt, err := time.Parse(time.RFC3339Nano, recordTime(round*100+22))
		if err != nil {
			t.Fatal(err)
		}
		ok, done := false, false
		for i := 0; i < 400 && (!ok || !done); i++ {
			for _, it := range d.ReadItems(buf) {
				ok = ok || it.Kind == ItemGap && it.GapReason == "buffer_overflow"
				done = done || it.Kind == ItemRecord && it.AgentCursor == last ||
					it.Kind == ItemGap && it.GapTo.Equal(lastAt)
			}
			time.Sleep(5 * time.Millisecond)
		}
		if !ok {
			t.Fatalf("round %d: no buffer_overflow gap", round)
		}
		select {
		case <-d.Done():
			t.Fatalf("round %d: durable reader ended: %v", round, d.Err())
		default:
		}
	}
}

// hubGaps is the gaps the hubs have sent so far.
func hubGaps(hs *Hubs) uint64 {
	var n uint64
	for _, st := range hs.Stats() {
		n += st.GapsSent
	}
	return n
}

// fellBehind reports whether a subscriber is more than buffer events
// behind, or a gap was sent since before.
func fellBehind(hs *Hubs, before uint64, buffer int) bool {
	for _, st := range hs.Stats() {
		if st.MaxBufferDepth > buffer {
			return true
		}
	}
	return hubGaps(hs) > before
}

// The gap of a cursor the agent could not place says that reading began
// anew, also when a reader fell behind and never saw that gap itself.
func TestUpstreamExpiryRestarts(t *testing.T) {
	frames := make(chan agentclient.Frame, 64)
	hs, a := newTestHubs(t, HubOptions{ReplayEvents: 8, BufferEvents: 4}, feed(frames))
	d, err := hs.Subscribe(t.Context(), a, SubscribeOptions{Durable: true, AgentCursor: "ac-0"})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	expired := agentclient.Frame{Event: "gap", Data: `{"reason":"cursor_expired","afterSeq":0}`}
	send(t, frames, expired)
	send(t, frames, logFrame(1))
	if items := readAll(t, d, 1); !items[0].Restart || items[0].GapReason != "cursor_expired" {
		t.Fatalf("items = %+v, want a restart first", items)
	}
	for round, first := range []agentclient.Frame{expired, logFrame(100)} {
		gaps := hubGaps(hs)
		send(t, frames, first)
		for n := 2; n <= 21; n++ {
			send(t, frames, logFrame(round*100+n))
		}
		for i := 0; i < 400 && !fellBehind(hs, gaps, 20); i++ {
			time.Sleep(5 * time.Millisecond)
		}
		items := d.ReadItems(make([]Item, 16))
		if len(items) != 1 || items[0].GapReason != "buffer_overflow" || items[0].Restart != (round == 0) {
			t.Fatalf("round %d: items = %+v", round, items)
		}
	}
}
