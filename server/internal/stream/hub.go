package stream

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/agentclient"
)

// Defaults of HubOptions. The reasons are in the evidence of T11.4.
const (
	// DefaultReplayEvents and DefaultReplayBytes bound what a hub keeps per
	// agent: the replay window a cursor can resume from, and the most any
	// subscriber can fall behind.
	DefaultReplayEvents = 4096
	DefaultReplayBytes  = 8 << 20
	// DefaultBufferEvents and DefaultBufferBytes bound how far one
	// subscriber may fall behind before it skips to the newest data.
	DefaultBufferEvents = 2048
	DefaultBufferBytes  = 4 << 20
	// DefaultOverflowWindow: a second overflow within it ends the
	// subscriber.
	DefaultOverflowWindow = time.Minute
	// DefaultGrace keeps a hub, and its agent connection, open after its
	// last subscriber leaves, so a page switch does not reconnect.
	DefaultGrace = 10 * time.Second
	// DefaultMinBackoff and DefaultMaxBackoff space reconnections.
	DefaultMinBackoff = time.Second
	DefaultMaxBackoff = time.Minute
	// durableWait is short: while the store is down ingestion can't join,
	// and live readers go on without it.
	durableWait = 2 * time.Second
)

// HubOptions configure the per-agent hubs. Zero values take the defaults.
type HubOptions struct {
	ReplayEvents, ReplayBytes int
	BufferEvents, BufferBytes int
	OverflowWindow            time.Duration
	Grace                     time.Duration
	// Tail is the history the agent sends when a hub connects without a
	// cursor: 0, the default, starts at the live end of the log.
	Tail                   int
	MinBackoff, MaxBackoff time.Duration
	// Rand drives the backoff jitter; nil is math/rand/v2.
	Rand func() float64
	// Logger receives connection records, never record content.
	Logger *slog.Logger
	// Done closes when the server shuts down; every hub then stops.
	Done <-chan struct{}
	// Now is the clock; nil is time.Now.
	Now func() time.Time
}

func (o *HubOptions) defaults() {
	def := func(v *int, d int) {
		if *v <= 0 {
			*v = d
		}
	}
	def(&o.ReplayEvents, DefaultReplayEvents)
	def(&o.ReplayBytes, DefaultReplayBytes)
	def(&o.BufferEvents, DefaultBufferEvents)
	def(&o.BufferBytes, DefaultBufferBytes)
	o.BufferEvents = min(o.BufferEvents, o.ReplayEvents)
	o.BufferBytes = min(o.BufferBytes, o.ReplayBytes)
	if o.OverflowWindow <= 0 {
		o.OverflowWindow = DefaultOverflowWindow
	}
	if o.Grace <= 0 {
		o.Grace = DefaultGrace
	}
	if o.MinBackoff <= 0 {
		o.MinBackoff = DefaultMinBackoff
	}
	if o.MaxBackoff <= 0 {
		o.MaxBackoff = DefaultMaxBackoff
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if o.Now == nil {
		o.Now = time.Now
	}
}

// Errors that end a subscription.
var (
	// ErrAgentRemoved: the agent was removed while the stream was open.
	ErrAgentRemoved = errors.New("agent removed")
	// ErrAgentChanged and ErrAgentDisabled are ErrAgentRemoved too: this
	// connection of the agent is over, and a pipeline reading it stops.
	// ErrAgentChanged: the agent has a new address or token, and so a new
	// connection. ErrAgentDisabled: the agent is registered but not read.
	ErrAgentChanged  = fmt.Errorf("%w: its registration changed", ErrAgentRemoved)
	ErrAgentDisabled = fmt.Errorf("%w: it is disabled", ErrAgentRemoved)
	// ErrShutdown: the server is stopping.
	ErrShutdown = errors.New("server shutting down")
)

// frameSource is an open agent stream.
type frameSource interface {
	Next() (agentclient.Frame, error)
	Close() error
}

// opener opens the agent's v1 stream after an agent cursor ("" for none).
type opener func(ctx context.Context, resume string, tail int) (frameSource, error)

func (a *Agent) opener() opener {
	if a.open != nil {
		return a.open
	}
	return func(ctx context.Context, resume string, tail int) (frameSource, error) {
		return a.Client.OpenLogStream(ctx, resume, tail)
	}
}

// Hubs keeps one hub per agent: one agent connection shared by every
// subscriber of that agent, each with its own bounded view of a shared
// ring of recent events.
type Hubs struct {
	o      HubOptions
	signer *signer

	mu   sync.Mutex
	hubs map[string]*hub
	wg   sync.WaitGroup
}

// NewHubs returns an empty set of hubs.
func NewHubs(o HubOptions) *Hubs {
	o.defaults()
	return &Hubs{o: o, signer: newSigner(), hubs: map[string]*hub{}}
}

// Wait waits until every hub has stopped. Hubs stop after their grace
// period, on RemoveAgent or when Done closes.
func (hs *Hubs) Wait() { hs.wg.Wait() }

// RemoveAgent closes the agent's hub. Its subscribers end with
// ErrAgentRemoved.
func (hs *Hubs) RemoveAgent(id string) {
	hs.mu.Lock()
	h := hs.hubs[id]
	delete(hs.hubs, id)
	hs.mu.Unlock()
	if h != nil {
		h.stop(ErrAgentRemoved)
	}
}

// Retire ends the agent's connection for good: its hub closes, and every
// subscription, open or still to come, ends with why. Another Agent with
// the same ID, such as one with a new address, is not affected.
func (hs *Hubs) Retire(a *Agent, why error) {
	hs.mu.Lock()
	a.retired = why
	h := hs.hubs[a.ID]
	if h != nil && h.agent != a {
		h = nil
	}
	hs.mu.Unlock()
	if h != nil {
		h.stop(why)
	}
}

// AwaitDurable makes other subscribers wait, for at most durableWait, until
// the agent's durable subscriber has joined for the first time. The hub
// then opens the agent's stream at the durable subscriber's position; a
// live reader that came first would open it at the end of the log.
func (hs *Hubs) AwaitDurable(a *Agent) {
	hs.mu.Lock()
	defer hs.mu.Unlock()
	if a.durable == nil {
		a.durable = make(chan struct{})
	}
}

// awaitDurable is the wait AwaitDurable asks for.
func (hs *Hubs) awaitDurable(ctx context.Context, a *Agent) {
	hs.mu.Lock()
	joined := a.durable
	hs.mu.Unlock()
	if joined == nil {
		return
	}
	t := time.NewTimer(durableWait)
	defer t.Stop()
	select {
	case <-joined:
	case <-t.C:
	case <-ctx.Done():
	}
}

// HubStats are a hub's diagnostics. They hold no record content.
type HubStats struct {
	AgentID        string
	Connected      bool
	Subscribers    int
	MaxBufferDepth int // events the furthest-behind subscriber has not read
	HeldEvents     int // events in the replay window
	HeldBytes      int
	GapsSent       uint64
	Reconnects     uint64
}

// Stats returns one entry per open hub.
func (hs *Hubs) Stats() []HubStats {
	hs.mu.Lock()
	list := make([]*hub, 0, len(hs.hubs))
	for _, h := range hs.hubs {
		list = append(list, h)
	}
	hs.mu.Unlock()
	out := make([]HubStats, 0, len(list))
	for _, h := range list {
		out = append(out, h.stats())
	}
	return out
}

// SubscribeOptions say where a subscription starts and what kind it is.
type SubscribeOptions struct {
	// From is the cursor to resume after; nil starts at the newest data.
	from *cursor
	// issued is false for a cursor this process did not sign.
	issued bool
	// Durable marks the ingest subscriber: it keeps the hub open and
	// survives agent errors that end the others.
	Durable bool
	// AgentCursor is the agent cursor a durable subscriber resumes after.
	// A hub this subscription starts opens the agent's stream there; on a
	// hub already running the subscriber starts after the held event with
	// that cursor, or at the oldest held event with its position reported
	// as expired when none has it.
	AgentCursor string
}

// Subscribe joins the agent's hub, starting it when needed. It waits for
// the hub's first connection attempt, and returns that attempt's error
// when the hub is not connected; a hub retries on its own schedule, so
// many callers never make the agent see more than one attempt at a time.
func (hs *Hubs) Subscribe(ctx context.Context, a *Agent, so SubscribeOptions) (*Subscriber, error) {
	if !so.Durable {
		hs.awaitDurable(ctx, a)
	}
	hs.mu.Lock()
	select {
	case <-hs.o.Done:
		hs.mu.Unlock()
		return nil, ErrShutdown
	default:
	}
	if err := a.retired; err != nil {
		hs.mu.Unlock()
		return nil, err
	}
	h := hs.hubs[a.ID]
	var replaced *hub
	if h != nil && h.agent != a {
		replaced = h
	}
	started := false
	if h == nil || replaced != nil || h.isClosed() {
		h = hs.start(a, so.AgentCursor)
		started = true
	}
	s := h.add(so, started)
	if so.Durable && a.durable != nil && !a.joined {
		a.joined = true
		close(a.durable)
	}
	hs.mu.Unlock()
	if replaced != nil {
		replaced.stop(ErrAgentRemoved)
	}

	select {
	case <-h.ready:
	case <-ctx.Done():
		s.Close()
		return nil, ctx.Err()
	}
	h.mu.Lock()
	err := h.downErr
	h.mu.Unlock()
	if err != nil && !so.Durable {
		s.Close()
		return nil, err
	}
	return s, nil
}

// start creates and runs a hub that opens the agent's stream after resume
// ("" for its live end). hs.mu is held.
func (hs *Hubs) start(a *Agent, resume string) *hub {
	var e [8]byte
	_, _ = rand.Read(e[:])
	ctx, cancel := context.WithCancel(context.Background())
	h := &hub{
		hs:     hs,
		agent:  a,
		open:   a.opener(),
		epoch:  binary.BigEndian.Uint64(e[:]) | 1,
		ring:   make([]event, hs.o.ReplayEvents),
		first:  1,
		subs:   map[*Subscriber]struct{}{},
		ready:  make(chan struct{}),
		cancel: cancel,
	}
	hs.hubs[a.ID] = h
	hs.wg.Add(2)
	go func() {
		defer hs.wg.Done()
		select {
		case <-hs.o.Done:
			h.stop(ErrShutdown)
		case <-ctx.Done():
		}
	}()
	go func() {
		defer hs.wg.Done()
		h.run(ctx, resume)
	}()
	return h
}

// eventKind tells what a ring entry is.
type eventKind uint8

const (
	kindLog eventKind = iota + 1
	kindCheckpoint
	kindGap
)

// event is one entry of a hub's ring. Its fields never change once stored,
// so subscribers read them without copying the bytes.
type event struct {
	seq  uint64
	kind eventKind
	// body is the JSON after the per-connection number: for a log event
	// everything after `{"seq":N`, for a gap everything after
	// `{"reason":R,"afterSeq":N`.
	body   []byte
	reason string // gap reason
	// restart marks the gap where the agent no longer had our position and
	// reading began again at its live end.
	restart bool
	source  *logSource // log source, for gap reports
	at      string     // record time of a log event, "" when unknown
	// cursor is the agent cursor after a log or checkpoint event, "" when
	// the agent sent none; offset and recordAt locate a log event's offset
	// and record for durable readers.
	cursor   string
	offset   int64
	recordAt int
	size     int
	cum      uint64 // bytes of every event up to this one
}

type logSource struct {
	ID         string `json:"id"`
	Path       string `json:"path"`
	Generation int64  `json:"generation"`
}

// hub is the shared stream of one agent.
type hub struct {
	hs     *Hubs
	agent  *Agent
	open   opener
	epoch  uint64
	cancel context.CancelFunc

	mu      sync.Mutex
	ring    []event // circular, len = ReplayEvents
	head    int     // index of the oldest event
	n       int     // events held
	bytes   int     // bytes held
	first   uint64  // seq of the oldest event held (last+1 when empty)
	restart uint64  // seq of the newest restart gap, 0 before any
	last    uint64  // seq of the newest event, 0 before any
	baseCum uint64  // cum of the event before first
	subs    map[*Subscriber]struct{}
	grace   *time.Timer
	closed  bool
	endErr  error // why the hub stopped

	ready     chan struct{} // closed after the first connection attempt
	readyOnce sync.Once
	connected bool
	downErr   error // the last attempt's error while not connected

	gapsSent   uint64
	reconnects uint64
}

// add registers a subscriber and sets where it starts; started says this
// subscription started the hub. hs.mu is held.
func (h *hub) add(so SubscribeOptions, started bool) *Subscriber {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.grace != nil {
		h.grace.Stop()
		h.grace = nil
	}
	s := &Subscriber{h: h, durable: so.Durable, wake: make(chan struct{}, 1), done: make(chan struct{}), next: h.last + 1}
	switch c := so.AgentCursor; {
	case started:
		// The hub was started for this subscriber, so everything it holds
		// came after this subscription began, even events its agent
		// connection stored before this subscriber was registered.
		s.next = h.first
	case c == "" && so.Durable:
		// A durable reader with no position yet takes everything held.
		s.next = h.first
	case c != "":
		s.next, s.expired = h.first, true
		for seq := h.last; seq >= h.first && seq > 0; seq-- {
			if h.at(seq).cursor == c {
				s.next, s.expired = seq+1, false
				break
			}
		}
	}
	if c := so.from; c != nil {
		switch {
		case so.issued && c.epoch == h.epoch && c.seq+1 >= h.first && c.seq <= h.last:
			s.next = c.seq + 1
		default:
			// Issued by another hub run or process, or older than the
			// replay window: restart at the oldest event still held.
			s.next = h.first
			s.expired = true
		}
	}
	h.subs[s] = struct{}{}
	if h.next(s) {
		s.notify()
	}
	return s
}

func (h *hub) isClosed() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.closed
}

// next reports whether s has something to read. h.mu is held.
func (h *hub) next(s *Subscriber) bool { return s.next <= h.last }

// remove unregisters a subscriber and starts the grace period when it was
// the last.
func (h *hub) remove(s *Subscriber) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.subs[s]; !ok {
		return
	}
	delete(h.subs, s)
	if len(h.subs) == 0 && !h.closed {
		h.grace = time.AfterFunc(h.hs.o.Grace, h.expire)
	}
}

// expire closes a hub whose grace period passed with no subscriber.
func (h *hub) expire() {
	h.hs.mu.Lock()
	h.mu.Lock()
	idle := len(h.subs) == 0 && !h.closed
	if idle && h.hs.hubs[h.agent.ID] == h {
		delete(h.hs.hubs, h.agent.ID)
	}
	h.mu.Unlock()
	h.hs.mu.Unlock()
	if idle {
		h.stop(nil)
	}
}

// stop closes the hub; its subscribers end with err.
func (h *hub) stop(err error) {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.closed = true
	h.endErr = err
	if h.grace != nil {
		h.grace.Stop()
	}
	for s := range h.subs {
		s.end(err)
	}
	h.mu.Unlock()
	h.hs.mu.Lock()
	if h.hs.hubs[h.agent.ID] == h {
		delete(h.hs.hubs, h.agent.ID)
	}
	h.hs.mu.Unlock()
	h.cancel()
}

// append stores an event and wakes the subscribers. The ring drops its
// oldest events to stay within the replay bounds; a subscriber that had
// not read them finds out when it next reads.
func (h *hub) append(ev event) {
	ev.size = len(ev.body) + len(ev.reason) + 32
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	limit := h.hs.o.ReplayBytes
	for h.n > 0 && (h.n == len(h.ring) || h.bytes+ev.size > limit) {
		old := &h.ring[h.head]
		h.baseCum = old.cum
		h.bytes -= old.size
		*old = event{}
		h.head = (h.head + 1) % len(h.ring)
		h.n--
		h.first++
	}
	h.last++
	ev.seq = h.last
	if ev.restart {
		h.restart = ev.seq
	}
	ev.cum = h.baseCum + uint64(h.bytes+ev.size) //nolint:gosec // sizes are positive
	h.ring[(h.head+h.n)%len(h.ring)] = ev
	h.n++
	h.bytes += ev.size
	if h.n == 1 {
		h.first = ev.seq
	}
	for s := range h.subs {
		s.notify()
	}
}

// at returns the event with seq, which must be held. h.mu is held.
func (h *hub) at(seq uint64) *event {
	return &h.ring[(h.head+int(seq-h.first))%len(h.ring)] //nolint:gosec // seq is within the ring
}

// cumBefore is the cum of the event before seq. h.mu is held.
func (h *hub) cumBefore(seq uint64) uint64 {
	if seq <= h.first {
		return h.baseCum
	}
	return h.at(seq - 1).cum
}

func (h *hub) stats() HubStats {
	h.mu.Lock()
	defer h.mu.Unlock()
	st := HubStats{AgentID: h.agent.ID, Connected: h.connected, Subscribers: len(h.subs),
		HeldEvents: h.n, HeldBytes: h.bytes, GapsSent: h.gapsSent, Reconnects: h.reconnects}
	for s := range h.subs {
		if d := int(h.last + 1 - min(s.next, h.last+1)); d > st.MaxBufferDepth { //nolint:gosec // bounded by the ring
			st.MaxBufferDepth = d
		}
	}
	return st
}

// --- the agent connection -------------------------------------------------

// errAgentEnded: the agent closed the stream on purpose with an end event.
type errAgentEnded struct{ retry time.Duration }

func (e errAgentEnded) Error() string { return "the agent ended the stream" }

// run keeps one agent connection open until the hub stops, opening it after
// resume and reconnecting from the last agent cursor with backoff.
func (h *hub) run(ctx context.Context, resume string) {
	o := h.hs.o
	bo := agentclient.Backoff{Min: o.MinBackoff, Max: o.MaxBackoff, Rand: o.Rand}
	defer func() {
		h.setState(false, ErrShutdown)
		h.mu.Lock()
		closed := h.closed
		h.mu.Unlock()
		if !closed {
			h.stop(ErrShutdown)
		}
	}()
	for ctx.Err() == nil {
		src, err := h.open(ctx, resume, o.Tail)
		var se *agentclient.StatusError
		if err != nil && resume != "" && errors.As(err, &se) && se.Status == http.StatusBadRequest {
			// The agent no longer knows our position (its state was reset):
			// start again at its live end and tell every reader what was lost.
			resume = ""
			// Its records from here on are new, whatever their offsets: they
			// may even come from another agent at the same address.
			g := gapEvent("cursor_expired")
			g.restart = true
			h.append(g)
			src, err = h.open(ctx, resume, o.Tail)
		}
		if err == nil {
			h.setState(true, nil)
			var got bool
			resume, got, err = h.read(src, resume)
			_ = src.Close()
			if got {
				bo.Reset()
			}
			if ctx.Err() != nil {
				return
			}
			if permanent(err) {
				h.setState(false, err)
			} else {
				// A stream that broke after it opened is retried; readers
				// that arrive meanwhile wait for it.
				h.setState(false, nil)
			}
		} else {
			// Readers that arrive while the agent cannot be reached get this
			// error at once instead of an attempt of their own.
			h.setState(false, err)
		}
		if permanent(err) {
			h.endNonDurable(err)
		}
		wait := bo.Next()
		var ended errAgentEnded
		if errors.As(err, &ended) && bo.Attempts() == 1 {
			wait = ended.retry
		}
		h.mu.Lock()
		h.reconnects++
		h.mu.Unlock()
		o.Logger.LogAttrs(ctx, slog.LevelWarn, "agent stream reconnecting",
			slog.String("agent_id", h.agent.ID), slog.String("error", err.Error()),
			slog.Duration("wait", wait), slog.Int("attempt", bo.Attempts()))
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
}

// setState records whether the hub is connected and the last error.
func (h *hub) setState(up bool, err error) {
	h.mu.Lock()
	h.connected = up
	if up {
		h.downErr = nil
	} else if err != nil {
		h.downErr = err
	}
	h.mu.Unlock()
	h.readyOnce.Do(func() { close(h.ready) })
}

// endNonDurable ends every subscriber but the durable ones.
func (h *hub) endNonDurable(err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.subs {
		if !s.durable {
			s.end(err)
		}
	}
}

// permanent reports whether an agent error will not clear by retrying
// soon, so open streams end and their clients see why.
func permanent(err error) bool {
	var se *agentclient.StatusError
	if errors.As(err, &se) {
		switch se.Status {
		case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusBadRequest:
			return true
		}
	}
	return errors.Is(err, agentclient.ErrIncompatible)
}

// read takes frames until the stream breaks. It returns the last agent
// cursor seen and whether any event came.
func (h *hub) read(src frameSource, resume string) (string, bool, error) {
	got := false
	for {
		f, err := src.Next()
		if err != nil {
			return resume, got, err
		}
		if f.IsComment() {
			continue
		}
		got = true
		if f.HasID && f.ID != "" {
			resume = f.ID
		}
		switch f.Event {
		case "log":
			ev, err := logEvent(h.agent.ID, f.Data)
			if err != nil {
				return resume, got, err
			}
			ev.cursor = f.ID
			h.append(ev)
		case "checkpoint":
			h.append(event{kind: kindCheckpoint, cursor: f.ID})
		case "gap":
			ev, err := upstreamGap(f.Data)
			if err != nil {
				return resume, got, err
			}
			// The agent knew the cursor but lost the place in its log, so it
			// goes on at the live end and counts generations from 1 again.
			ev.restart = ev.reason == "cursor_expired"
			h.append(ev)
		case "end":
			var e struct {
				RetryAfterMs *int64 `json:"retryAfterMs"`
			}
			_ = json.Unmarshal([]byte(f.Data), &e)
			retry := time.Duration(0)
			if e.RetryAfterMs != nil && *e.RetryAfterMs > 0 {
				retry = min(time.Duration(*e.RetryAfterMs)*time.Millisecond, h.hs.o.MaxBackoff)
			}
			return resume, got, errAgentEnded{retry: retry}
		case "error":
			// cursor_expired is followed by a gap and the stream goes on;
			// any other error is followed by the end of the connection.
		}
	}
}

// upstreamLog is the agent's log event. Its seq, agentId and historical
// are the agent's own and are not passed on.
type upstreamLog struct {
	Source *logSource      `json:"source"`
	Offset *int64          `json:"offset"`
	Record json.RawMessage `json:"record"`
}

var errBadEvent = fmt.Errorf("%w: the agent sent an event this dashboard cannot read", agentclient.ErrIncompatible)

// logEvent turns the agent's log event into the ring's form, with the
// dashboard's agent ID.
func logEvent(agentID, data string) (event, error) {
	var l upstreamLog
	if err := json.Unmarshal([]byte(data), &l); err != nil || l.Source == nil || l.Offset == nil ||
		l.Source.ID == "" || l.Source.Path == "" || l.Source.Generation < 1 || *l.Offset < 0 ||
		len(l.Record) == 0 || l.Record[0] != '{' {
		return event{}, errBadEvent
	}
	var ts struct {
		Timestamp *string `json:"timestamp"`
	}
	_ = json.Unmarshal(l.Record, &ts)
	src, _ := json.Marshal(l.Source)
	id, _ := json.Marshal(agentID)
	var b bytes.Buffer
	b.Grow(len(l.Record) + len(src) + 64)
	b.WriteString(`,"agentId":`)
	b.Write(id)
	b.WriteString(`,"source":`)
	b.Write(src)
	b.WriteString(`,"offset":`)
	b.WriteString(strconv.FormatInt(*l.Offset, 10))
	b.WriteString(`,"record":`)
	recordAt := b.Len()
	if err := json.Compact(&b, l.Record); err != nil {
		return event{}, errBadEvent
	}
	b.WriteByte('}')
	ev := event{kind: kindLog, body: b.Bytes(), source: l.Source, offset: *l.Offset, recordAt: recordAt}
	if ts.Timestamp != nil {
		ev.at = *ts.Timestamp
	}
	return ev, nil
}

type gapBody struct {
	Source       *logSource `json:"source"`
	From         *string    `json:"from"`
	To           *string    `json:"to"`
	SkippedBytes *int64     `json:"skippedBytes"`
	ApproxCount  *int64     `json:"approxCount"`
}

var gapReasons = map[string]bool{"rotated": true, "truncated": true, "source_missing": true,
	"buffer_overflow": true, "cursor_expired": true}

// upstreamGap passes on the agent's gap event, without its afterSeq.
func upstreamGap(data string) (event, error) {
	var g struct {
		Reason string `json:"reason"`
		gapBody
	}
	if err := json.Unmarshal([]byte(data), &g); err != nil || !gapReasons[g.Reason] {
		return event{}, errBadEvent
	}
	return gapEventBody(g.Reason, g.gapBody), nil
}

func gapEvent(reason string) event { return gapEventBody(reason, gapBody{}) }

func gapEventBody(reason string, g gapBody) event {
	b, _ := json.Marshal(g)
	body := append([]byte{','}, b[1:]...) // drop the opening brace
	return event{kind: kindGap, reason: reason, body: body, source: g.Source}
}
