// Package stream serves GET /api/v1/agents/{agentId}/logs/stream: it signs
// the caller in, subscribes it to the agent's hub and writes the v1 events
// of api/events/ (log, checkpoint, gap, end, error), flushing as it goes.
//
// Each agent has one hub (hub.go): one connection to the agent's v1 stream,
// shared by every subscriber, each with its own bounded position in a
// shared ring of recent events (subscriber.go). A slow reader skips ahead
// with a gap and never stalls the others. Each stream is authorized on connect and re-checked while it is
// open (policy): at least every RecheckInterval, and at once when the
// caller's role, access, account or sessions change. A caller that lost
// access gets end with reason revoked.
package stream

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/agentclient"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/apitime"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/auth"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/policy"
)

// Defaults of Options.
const (
	DefaultPingInterval = 15 * time.Second
	DefaultMaxDuration  = 30 * time.Minute
	// DefaultWriteTimeout ends a stream whose client takes this long to
	// accept one write.
	DefaultWriteTimeout = 30 * time.Second
	// DefaultRecheckInterval is how often an open stream re-checks that
	// its caller may still read it, besides when told of a change.
	DefaultRecheckInterval = 30 * time.Second
	// retryAfter is what an end event asks a client to wait before it
	// reconnects.
	retryAfter = time.Second
	// batchEvents is how many events one read takes before a flush.
	batchEvents = 256
	// MaxTail is the most recent records a stream may ask for (the
	// contract's StreamTailQuery).
	MaxTail = 5000
)

// Agent is an agent the dashboard streams from.
type Agent struct {
	ID     string
	Client *agentclient.Client
	// open replaces Client in tests.
	open opener

	// Guarded by Hubs.mu. retired says why this connection is over;
	// durable closes, and joined is set, once the durable subscriber has
	// joined; durable is nil when nobody waits for that.
	retired error
	durable chan struct{}
	joined  bool
}

// ErrUnknownAgent: no agent with the ID is registered.
var ErrUnknownAgent = errors.New("agent not registered")

// Options configure New.
type Options struct {
	// Auth signs callers in. Nil refuses everyone.
	Auth auth.Authenticator
	// Policy decides whether a caller may read an agent's stream; nil
	// means policy.RoleOnly.
	Policy policy.Source
	// Changes wakes open streams when their caller's access may have
	// changed; nil leaves them to the periodic re-check.
	Changes *policy.Changes
	// RecheckInterval is how often an open stream re-checks its caller;
	// zero means DefaultRecheckInterval.
	RecheckInterval time.Duration
	// Agents finds a registered agent: ErrUnknownAgent when there is none,
	// ErrAgentDisabled when it is not read. It returns the same Agent for
	// as long as its registration stays. Nil means only Agent.
	Agents func(id string) (*Agent, error)
	// Agent is the only agent when Agents is nil; nil means none.
	Agent *Agent
	// Logger receives one record per stream; nil discards them.
	Logger *slog.Logger
	// Done closes when the server starts shutting down. Open streams then
	// send end with reason server_shutdown, and the hubs stop.
	Done <-chan struct{}
	// PingInterval is how often a comment line goes out while nothing else
	// does. MaxDuration ends a stream with reason timeout. WriteTimeout
	// ends a stream whose client stops accepting data.
	PingInterval time.Duration
	MaxDuration  time.Duration
	WriteTimeout time.Duration
	// Hub configures the per-agent hubs; its Logger and Done default to
	// these options'.
	Hub HubOptions
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

// Handler serves the stream operation.
type Handler struct {
	o    Options
	hubs *Hubs
}

// New returns the handler.
func New(o Options) *Handler {
	if o.Auth == nil {
		o.Auth = auth.DenyAll{}
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if o.PingInterval <= 0 {
		o.PingInterval = DefaultPingInterval
	}
	if o.MaxDuration <= 0 {
		o.MaxDuration = DefaultMaxDuration
	}
	if o.WriteTimeout <= 0 {
		o.WriteTimeout = DefaultWriteTimeout
	}
	if o.Policy == nil {
		o.Policy = policy.RoleOnly{}
	}
	if o.RecheckInterval <= 0 {
		o.RecheckInterval = DefaultRecheckInterval
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Hub.Logger == nil {
		o.Hub.Logger = o.Logger
	}
	if o.Hub.Done == nil {
		o.Hub.Done = o.Done
	}
	if o.Hub.Now == nil {
		o.Hub.Now = o.Now
	}
	if o.Agents == nil {
		o.Agents = func(id string) (*Agent, error) {
			if o.Agent == nil || o.Agent.ID != id {
				return nil, ErrUnknownAgent
			}
			return o.Agent, nil
		}
	}
	return &Handler{o: o, hubs: NewHubs(o.Hub)}
}

// Hubs returns the handler's hubs, for the ingest subscriber (T12.1), the
// agent registry (T11.1) and diagnostics.
func (h *Handler) Hubs() *Hubs { return h.hubs }

// Error codes of the contract this handler writes.
const (
	codeUnauthorized      = "unauthorized"
	codeForbidden         = "forbidden"
	codeNotFound          = "not_found"
	codeCursorInvalid     = "cursor_invalid"
	codeCursorExpired     = "cursor_expired"
	codeAgentUnreachable  = "agent_unreachable"
	codeAgentIncompatible = "agent_incompatible"
	codeAgentDisabled     = "agent_disabled"
	codeUnavailable       = "unavailable"
	codeSlowConsumer      = "slow_consumer"
	codeValidationFailed  = "validation_failed"
)

// StreamAgentLogs implements httpapi.StreamHandler.
func (h *Handler) StreamAgentLogs(w http.ResponseWriter, r *http.Request, agentID gen.AgentIdPath, params gen.StreamAgentLogsParams) {
	principal, err := h.o.Auth.Authenticate(r)
	if err != nil {
		w.Header().Set("WWW-Authenticate", `Bearer realm="traefik-log-dashboard"`)
		httpapi.WriteError(w, r, http.StatusUnauthorized, codeUnauthorized, "Sign in to read this stream.", nil)
		return
	}
	// Watch for access changes before access is decided, so a change made
	// at any time after this check, even before the stream answers, wakes
	// the stream at once instead of waiting for the periodic re-check.
	var changed <-chan struct{}
	if h.o.Changes != nil {
		changed = h.o.Changes.Watch(principal.ID)
	}
	// Access is decided before the agent is looked up, so a denied agent
	// answers 403 whether or not it exists.
	switch allowed, err := h.allowed(r, principal.ID, agentID); {
	case err != nil:
		httpapi.WriteError(w, r, http.StatusServiceUnavailable, codeUnavailable, "The server cannot check access right now.", nil)
		return
	case !allowed:
		httpapi.WriteError(w, r, http.StatusForbidden, codeForbidden, "You don't have access to this agent's stream.", nil)
		return
	}
	agent, err := h.o.Agents(agentID)
	if err != nil {
		h.writeUpstreamError(w, r, err)
		return
	}

	var so SubscribeOptions
	if raw := pickCursor(params); raw != "" {
		c, issued, err := h.hubs.signer.decode(raw)
		if err != nil || c.agentID != agent.ID {
			httpapi.WriteError(w, r, http.StatusBadRequest, codeCursorInvalid,
				"The cursor was not issued for this agent's stream.", nil)
			return
		}
		so.from, so.issued = &c, issued
	}

	tail := 0
	if params.Tail != nil {
		tail = *params.Tail
	}
	if tail < 0 || tail > MaxTail {
		httpapi.WriteError(w, r, http.StatusBadRequest, codeValidationFailed,
			"tail must be between 0 and "+strconv.Itoa(MaxTail)+".", map[string]any{"field": "tail"})
		return
	}

	// A stream outlives the server's write timeout; each write gets its own.
	if err := httpapi.LiftWriteDeadline(w); err != nil {
		httpapi.WriteError(w, r, http.StatusInternalServerError, "internal", "The server cannot stream on this connection.", nil)
		return
	}

	sub, err := h.hubs.Subscribe(r.Context(), agent, so)
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		h.writeUpstreamError(w, r, err)
		return
	}
	defer sub.Close()

	s := &session{
		w:       w,
		rc:      http.NewResponseController(w),
		o:       h.o,
		signer:  h.hubs.signer,
		sub:     sub,
		open:    agent.opener(),
		tail:    tail,
		resumed: so.from != nil,
		agentID: agent.ID,
		reqID:   httpapi.RequestIDFrom(r.Context()),
		buf:     make([]event, 0, batchEvents),
		userID:  principal.ID,
		changed: changed,
		recheck: func() bool {
			ok, err := h.allowed(r, principal.ID, agent.ID)
			if err != nil {
				// The store can't answer now. Access is not widened by
				// a failed read, so the stream goes on until the next
				// check that can answer.
				h.o.Logger.WarnContext(r.Context(), "stream access re-check failed",
					"request_id", httpapi.RequestIDFrom(r.Context()), "error", err.Error())
				return true
			}
			return ok
		},
	}
	reason := s.run(r.Context())
	h.o.Logger.LogAttrs(r.Context(), slog.LevelInfo, "stream ended",
		slog.String("request_id", s.reqID),
		slog.String("principal", principal.ID),
		slog.String("agent_id", agent.ID),
		slog.String("reason", reason),
		slog.Int64("records", s.seq),
		slog.Int("gaps", s.gaps),
		slog.Bool("resumed", so.from != nil),
	)
}

// allowed reports whether the request's caller, still the user it was
// when the stream opened, may read the agent's stream now. A credential
// that no longer signs in, such as a revoked session, is not allowed. An
// error means the answer is unknown.
func (h *Handler) allowed(r *http.Request, userID, agentID string) (bool, error) {
	p, err := h.o.Auth.Authenticate(r)
	switch {
	case errors.Is(err, auth.ErrUnauthenticated):
		return false, nil
	case err != nil:
		return false, err
	case p.ID != userID:
		return false, nil
	}
	sub, err := h.o.Policy.Subject(r.Context(), p)
	if err != nil {
		return false, err
	}
	return policy.Can(sub, policy.LogsRead, agentID), nil
}

// pickCursor returns the resume cursor; Last-Event-ID wins over the query.
func pickCursor(p gen.StreamAgentLogsParams) string {
	if p.LastEventID != nil && *p.LastEventID != "" {
		return *p.LastEventID
	}
	if p.Cursor != nil {
		return *p.Cursor
	}
	return ""
}

// writeUpstreamError answers a stream that could not start.
func (h *Handler) writeUpstreamError(w http.ResponseWriter, r *http.Request, err error) {
	var se *agentclient.StatusError
	switch {
	case errors.Is(err, ErrShutdown):
		httpapi.WriteError(w, r, http.StatusServiceUnavailable, codeUnavailable, "The server is shutting down.", nil)
	case errors.Is(err, ErrAgentChanged):
		httpapi.WriteError(w, r, http.StatusServiceUnavailable, codeUnavailable, "The agent's settings are changing. Try again.", nil)
	case errors.Is(err, ErrAgentDisabled):
		httpapi.WriteError(w, r, http.StatusBadGateway, codeAgentDisabled, "The agent is disabled; enable it to read from it.", nil)
	case errors.Is(err, ErrUnknownAgent), errors.Is(err, ErrAgentRemoved):
		httpapi.WriteError(w, r, http.StatusNotFound, codeNotFound, "No agent has this ID.", nil)
	case errors.As(err, &se) && (se.Status == http.StatusTooManyRequests || se.Status == http.StatusServiceUnavailable):
		httpapi.WriteError(w, r, http.StatusServiceUnavailable, codeUnavailable,
			"The agent has too many open streams. Try again later.", map[string]any{"agentStatus": se.Status})
	case errors.As(err, &se) && (se.Status == http.StatusUnauthorized || se.Status == http.StatusForbidden):
		httpapi.WriteError(w, r, http.StatusBadGateway, codeAgentUnreachable,
			"The agent refused the dashboard's credentials.", map[string]any{"agentStatus": se.Status})
	case errors.As(err, &se) && se.Status == http.StatusNotFound,
		errors.Is(err, agentclient.ErrIncompatible):
		httpapi.WriteError(w, r, http.StatusBadGateway, codeAgentIncompatible,
			"The agent cannot stream its log to this dashboard.", nil)
	case errors.As(err, &se):
		httpapi.WriteError(w, r, http.StatusBadGateway, codeAgentUnreachable,
			"The agent could not open its log stream.", map[string]any{"agentStatus": se.Status})
	default:
		h.o.Logger.WarnContext(r.Context(), "agent stream failed to open",
			"request_id", httpapi.RequestIDFrom(r.Context()), "error", err.Error())
		httpapi.WriteError(w, r, http.StatusBadGateway, codeAgentUnreachable,
			"The dashboard could not reach the agent.", nil)
	}
}

// session is one open stream.
type session struct {
	w       http.ResponseWriter
	rc      *http.ResponseController
	o       Options
	signer  *signer
	sub     *Subscriber
	open    opener
	tail    int  // recent records asked for
	resumed bool // the client sent a cursor
	agentID string
	reqID   string
	buf     []event

	epoch  uint64
	seq    int64  // last log seq sent on this connection
	gaps   int    // gap events sent
	lastID string // last cursor sent as a frame id
	wrote  bool   // an event was written since the last ping tick
	sent   sentHistory

	userID  string          // the caller, whose changes wake the stream
	changed <-chan struct{} // closed when the caller's access may have changed
	recheck func() bool     // whether the caller may still read the stream
}

// run writes the stream until it ends and says why.
func (s *session) run(ctx context.Context) string {
	epoch, at, expired := s.sub.start()
	s.epoch = epoch
	s.arm()
	h := s.w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	h.Set("X-Content-Type-Options", "nosniff")
	s.w.WriteHeader(http.StatusOK)
	s.comment("stream opened")
	if expired {
		s.errorEvent(codeCursorExpired, "The resume position is no longer available.")
		s.gap(gapEvent("cursor_expired"))
	}
	s.checkpoint(at)
	if s.flush() != nil {
		return "client-gone"
	}
	if s.tail > 0 && (expired || !s.resumed) {
		if s.history(ctx, at) != nil {
			return "client-gone"
		}
	}

	ping := time.NewTicker(s.o.PingInterval)
	defer ping.Stop()
	limit := time.NewTimer(s.o.MaxDuration)
	defer limit.Stop()
	recheck := time.NewTicker(s.o.RecheckInterval)
	defer recheck.Stop()
	changed := s.changed

	for {
		select {
		case <-ctx.Done():
			return "client-gone"
		case <-changed:
			// Watch again before checking, so a change during the check
			// is not missed.
			changed = s.o.Changes.Watch(s.userID)
			if !s.recheck() {
				s.revoked()
				return "revoked"
			}
		case <-recheck.C:
			if !s.recheck() {
				s.revoked()
				return "revoked"
			}
		case <-s.o.Done:
			s.end("server_shutdown")
			return "server-shutdown"
		case <-limit.C:
			s.end("timeout")
			return "max-duration"
		case <-ping.C:
			if !s.wrote {
				s.arm()
				s.comment("ping")
				if s.flush() != nil {
					return "client-gone"
				}
			}
			s.wrote = false
		case <-s.sub.Wake():
			if reason := s.drain(); reason != "" {
				return reason
			}
		case <-s.sub.Done():
			// Events stored before the end still go out.
			if reason := s.drain(); reason != "" {
				return reason
			}
			return s.ended(s.sub.Err())
		}
	}
}

// drain writes what the subscriber has, flushing after each read. It
// returns a reason when the stream is over.
func (s *session) drain() string {
	for {
		evs, ov := s.sub.read(s.buf)
		if ov == nil && len(evs) == 0 {
			return ""
		}
		s.arm()
		if ov != nil {
			s.gap(ov.gap)
			if ov.slow {
				s.errorEvent(codeSlowConsumer, "The client read too slowly and fell behind twice.")
				_ = s.flush()
				return "slow-consumer"
			}
		}
		for i := range evs {
			ev := &evs[i]
			switch ev.kind {
			case kindLog:
				if s.sent.has(ev) {
					continue
				}
				s.seq++
				id := s.cursor(ev.seq)
				s.raw("log", id, `{"seq":`+strconv.FormatInt(s.seq, 10), ev.body)
			case kindCheckpoint:
				s.checkpoint(ev.seq)
			case kindGap:
				s.gap(*ev)
			}
		}
		if s.flush() != nil {
			return "client-gone"
		}
	}
}

// ended closes a stream the hub ended.
func (s *session) ended(err error) string {
	switch {
	case errors.Is(err, ErrShutdown):
		s.end("server_shutdown")
		return "server-shutdown"
	case errors.Is(err, ErrAgentChanged):
		s.errorEvent(codeUnavailable, "The agent's settings changed; connect again.")
		_ = s.flush()
		return "agent-changed"
	case errors.Is(err, ErrAgentDisabled):
		s.errorEvent(codeAgentDisabled, "The agent was disabled.")
		_ = s.flush()
		return "agent-disabled"
	case errors.Is(err, ErrAgentRemoved):
		s.errorEvent(codeNotFound, "The agent was removed.")
		_ = s.flush()
		return "agent-removed"
	}
	var se *agentclient.StatusError
	switch {
	case errors.As(err, &se) && (se.Status == http.StatusUnauthorized || se.Status == http.StatusForbidden):
		s.errorEvent(codeAgentUnreachable, "The agent refused the dashboard's credentials.")
	default:
		s.errorEvent(codeAgentIncompatible, "The agent sent something this dashboard cannot read.")
	}
	_ = s.flush()
	return "agent-error"
}

func (s *session) cursor(seq uint64) string {
	return s.signer.encode(cursor{agentID: s.agentID, epoch: s.epoch, seq: seq})
}

// --- events -------------------------------------------------------------

type checkpointEvent struct {
	Seq     int64        `json:"seq"`
	Cursor  string       `json:"cursor"`
	AgentID string       `json:"agentId"`
	At      apitime.Time `json:"at"`
}

type endEvent struct {
	Reason       string  `json:"reason"`
	RetryAfterMs *int64  `json:"retryAfterMs"`
	ResumeCursor *string `json:"resumeCursor"`
}

type errorEvent struct {
	Error     string `json:"error"`
	Message   string `json:"message"`
	RequestID string `json:"requestId"`
}

func (s *session) checkpoint(seq uint64) {
	id := s.cursor(seq)
	s.frame("checkpoint", id, checkpointEvent{
		Seq: s.seq, Cursor: id, AgentID: s.agentID, At: apitime.New(s.o.Now().UTC().Truncate(time.Millisecond)),
	})
}

func (s *session) gap(ev event) {
	s.gaps++
	s.raw("gap", "", `{"reason":"`+ev.reason+`","afterSeq":`+strconv.FormatInt(s.seq, 10), ev.body)
}

func (s *session) end(reason string) {
	retry := retryAfter.Milliseconds()
	s.endWith(reason, &retry)
}

// revoked ends a stream whose caller lost access. Reconnecting fails until
// access is restored, so the event asks for no retry.
func (s *session) revoked() { s.endWith("revoked", nil) }

func (s *session) endWith(reason string, retry *int64) {
	s.arm()
	ev := endEvent{Reason: reason, RetryAfterMs: retry}
	if s.lastID != "" {
		id := s.lastID
		ev.ResumeCursor = &id
	}
	s.frame("end", "", ev)
	_ = s.flush()
}

func (s *session) errorEvent(code, message string) {
	s.frame("error", "", errorEvent{Error: code, Message: message, RequestID: s.reqID})
}

// frame writes one event. Write errors show up at the next flush.
func (s *session) frame(event, id string, data any) {
	b, err := json.Marshal(data)
	if err != nil {
		// Every event type marshals; a failure here is a programming error.
		panic(fmt.Sprintf("stream: marshal %s event: %v", event, err))
	}
	s.raw(event, id, "", b)
}

// raw writes one event whose data is head followed by body.
func (s *session) raw(event, id, head string, body []byte) {
	buf := make([]byte, 0, len(head)+len(body)+len(id)+len(event)+24)
	if id != "" {
		buf = append(buf, "id: "...)
		buf = append(buf, id...)
		buf = append(buf, '\n')
		s.lastID = id
	}
	buf = append(buf, "event: "...)
	buf = append(buf, event...)
	buf = append(buf, "\ndata: "...)
	buf = append(buf, head...)
	buf = append(buf, body...)
	buf = append(buf, "\n\n"...)
	_, _ = s.w.Write(buf)
	s.wrote = true
}

func (s *session) comment(text string) {
	_, _ = io.WriteString(s.w, ": "+text+"\n\n")
}

// arm gives the writes that follow WriteTimeout to complete, so a client
// that stops reading cannot hold the stream open.
func (s *session) arm() {
	_ = s.rc.SetWriteDeadline(time.Now().Add(s.o.WriteTimeout))
}

// flush sends what was written. An error means the client is gone.
func (s *session) flush() error {
	return s.rc.Flush()
}
