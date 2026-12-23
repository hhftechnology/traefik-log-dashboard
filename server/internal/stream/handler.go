// Package stream serves GET /api/v1/agents/{agentId}/logs/stream: it signs
// the caller in, opens the agent's v3 log stream for each request and
// translates it into the v1 events of api/events/ (log, checkpoint, end,
// error), flushing as it goes.
//
// One reader means one agent request: the shared fan-out comes with T11.4,
// the agent registry with T11.1 and per-agent permissions with T09.6.
package stream

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/agentclient"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/apitime"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/auth"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi/gen"
)

// Defaults of Options.
const (
	DefaultPingInterval = 15 * time.Second
	DefaultMaxDuration  = 30 * time.Minute
	// retryAfter is what an end event asks a client to wait before it
	// reconnects.
	retryAfter = time.Second
	// maxPending bounds the records held while waiting for the agent's
	// cursor event, which follows every batch.
	maxPending = 100_000
)

// The legacy agent stream has no source ID, path or generation, so every
// record names the one access log it reads. T10.x puts the real ones on the
// wire.
const (
	legacySourceID   = "access"
	legacySourcePath = "access.log"
	legacyGeneration = 1
)

// Agent is the one agent this packet streams from.
type Agent struct {
	ID     string
	Client *agentclient.Client
}

// Options configure New.
type Options struct {
	// Auth signs callers in. Nil refuses everyone.
	Auth auth.Authenticator
	// Agent is the configured agent; nil means none, and every agent ID is
	// not found.
	Agent *Agent
	// Logger receives one record per stream; nil discards them.
	Logger *slog.Logger
	// Done closes when the server starts shutting down. Open streams then
	// send end with reason server_shutdown.
	Done <-chan struct{}
	// PingInterval is how often a comment line goes out while nothing else
	// does. MaxDuration ends a stream with reason timeout.
	PingInterval time.Duration
	MaxDuration  time.Duration
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

// Handler serves the stream operation.
type Handler struct {
	o Options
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
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Handler{o: o}
}

// Error codes of the contract this handler writes.
const (
	codeUnauthorized      = "unauthorized"
	codeNotFound          = "not_found"
	codeCursorInvalid     = "cursor_invalid"
	codeAgentUnreachable  = "agent_unreachable"
	codeAgentIncompatible = "agent_incompatible"
	codeUnavailable       = "unavailable"
)

// StreamAgentLogs implements httpapi.StreamHandler.
func (h *Handler) StreamAgentLogs(w http.ResponseWriter, r *http.Request, agentID gen.AgentIdPath, params gen.StreamAgentLogsParams) {
	principal, err := h.o.Auth.Authenticate(r)
	if err != nil {
		w.Header().Set("WWW-Authenticate", `Bearer realm="traefik-log-dashboard"`)
		httpapi.WriteError(w, r, http.StatusUnauthorized, codeUnauthorized, "Sign in to read this stream.", nil)
		return
	}
	agent := h.o.Agent
	if agent == nil || agent.ID != agentID {
		httpapi.WriteError(w, r, http.StatusNotFound, codeNotFound, "No agent has this ID.", nil)
		return
	}

	var resume *cursor
	if raw := pickCursor(params); raw != "" {
		c, err := parseCursor(raw)
		if err != nil || c.agentID != agent.ID || c.generation != legacyGeneration {
			httpapi.WriteError(w, r, http.StatusBadRequest, codeCursorInvalid,
				"The cursor was not issued for this agent's stream.", nil)
			return
		}
		resume = &c
	}

	// A stream outlives the server's write timeout.
	if err := httpapi.LiftWriteDeadline(w); err != nil {
		httpapi.WriteError(w, r, http.StatusInternalServerError, "internal", "The server cannot stream on this connection.", nil)
		return
	}

	position := agentclient.FromEnd
	if resume != nil {
		position = resume.offset
	}
	upstream, err := agent.Client.StreamAccessLogs(r.Context(), position)
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		h.writeUpstreamError(w, r, err)
		return
	}

	s := &session{
		w:        w,
		rc:       http.NewResponseController(w),
		agentID:  agent.ID,
		reqID:    httpapi.RequestIDFrom(r.Context()),
		now:      h.o.Now,
		start:    -1,
		lastOff:  -1,
		upstream: upstream,
	}
	if resume != nil {
		s.start = resume.offset
		s.skip = resume.skip
	}
	reason := s.run(r.Context(), h.o, resume)
	h.o.Logger.LogAttrs(r.Context(), slog.LevelInfo, "stream ended",
		slog.String("request_id", s.reqID),
		slog.String("principal", principal.ID),
		slog.String("agent_id", agent.ID),
		slog.String("reason", reason),
		slog.Int64("records", s.seq),
		slog.Bool("resumed", resume != nil),
	)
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

// writeUpstreamError answers a stream the agent would not open.
func (h *Handler) writeUpstreamError(w http.ResponseWriter, r *http.Request, err error) {
	var se *agentclient.StatusError
	switch {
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
	w        http.ResponseWriter
	rc       *http.ResponseController
	agentID  string
	reqID    string
	now      func() time.Time
	upstream *agentclient.Stream

	seq     int64       // last log seq sent
	start   int64       // byte offset the current batch starts at; -1 unknown
	skip    int64       // records still to skip after a resume
	pending []legacyLog // records of the batch, waiting for its cursor
	lastID  string      // last cursor sent as a frame id
	lastOff int64       // last offset sent
	wrote   bool        // an event was written since the last ping tick
}

type upstreamItem struct {
	f   agentclient.Frame
	err error
}

// run writes the stream until it ends and says why. It closes the agent
// request and waits for its reader before it returns.
func (s *session) run(ctx context.Context, o Options, resume *cursor) string {
	stop := make(chan struct{})
	items := make(chan upstreamItem)
	readerDone := make(chan struct{})
	defer func() {
		close(stop)
		_ = s.upstream.Close()
		<-readerDone
	}()
	go func() {
		defer close(readerDone)
		for {
			f, err := s.upstream.Next()
			select {
			case items <- upstreamItem{f, err}:
			case <-stop:
				return
			}
			if err != nil {
				return
			}
		}
	}()

	h := s.w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	h.Set("X-Content-Type-Options", "nosniff")
	s.w.WriteHeader(http.StatusOK)
	s.comment("stream opened")
	if resume != nil {
		s.checkpoint(resume.String())
	}
	if s.flush() != nil {
		return "client-gone"
	}

	ping := time.NewTicker(o.PingInterval)
	defer ping.Stop()
	limit := time.NewTimer(o.MaxDuration)
	defer limit.Stop()

	for {
		select {
		case <-ctx.Done():
			return "client-gone"
		case <-o.Done:
			s.end("server_shutdown")
			return "server-shutdown"
		case <-limit.C:
			s.end("timeout")
			return "max-duration"
		case <-ping.C:
			if !s.wrote {
				s.comment("ping")
				if s.flush() != nil {
					return "client-gone"
				}
			}
			s.wrote = false
		case it := <-items:
			if it.err != nil {
				return s.upstreamFailed(ctx, it.err)
			}
			done, reason := s.handle(it.f)
			if s.flush() != nil {
				return "client-gone"
			}
			if done {
				return reason
			}
		}
	}
}

// handle takes one legacy frame. It reports whether the stream is over.
func (s *session) handle(f agentclient.Frame) (bool, string) {
	switch f.Event {
	case "log":
		var l legacyLog
		if err := json.Unmarshal([]byte(f.Data), &l); err != nil || len(s.pending) >= maxPending {
			s.errorEvent(codeAgentIncompatible, "The agent sent a log record this dashboard cannot read.")
			return true, "agent-incompatible"
		}
		s.pending = append(s.pending, l)
	case "cursor":
		var c struct {
			Position *int64 `json:"position"`
		}
		if err := json.Unmarshal([]byte(f.Data), &c); err != nil || c.Position == nil || *c.Position < 0 {
			s.errorEvent(codeAgentIncompatible, "The agent sent a position this dashboard cannot read.")
			return true, "agent-incompatible"
		}
		s.batch(*c.Position)
	case "end":
		s.end("timeout")
		return true, "agent-timeout"
	}
	return false, ""
}

// batch sends the records held since the last cursor, then a checkpoint at
// end, the byte position after them.
//
// The legacy agent sends no per-record offset. A record's offset is set to
// end minus the records after it in the batch: each record took at least
// one byte, so this is at or above its real offset, below end, and goes up
// through the stream. A record's id resumes exactly: the batch start and how
// many records of the batch to skip. Only when the start is unknown, in the
// first batch of a stream opened at the end of the log, the id resumes after
// the whole batch, which the dashboard sends in one write.
func (s *session) batch(end int64) {
	n := int64(len(s.pending))
	for i := range s.pending {
		l := &s.pending[i]
		if s.skip > 0 {
			s.skip--
			continue
		}
		if !l.isAccess() {
			continue
		}
		off := max(end-n+int64(i), s.lastOff+1, 0)
		id := cursor{agentID: s.agentID, generation: legacyGeneration, offset: end}
		if s.start >= 0 {
			id = cursor{agentID: s.agentID, generation: legacyGeneration, offset: s.start, skip: int64(i) + 1}
		}
		s.seq++
		s.lastOff = off
		s.frame("log", id.String(), logEvent{
			Seq:     s.seq,
			AgentID: s.agentID,
			Source:  logSource{ID: legacySourceID, Path: legacySourcePath, Generation: legacyGeneration},
			Offset:  off,
			Record:  l.toRecord(),
		})
	}
	s.pending = s.pending[:0]
	s.start = end
	s.checkpoint(cursor{agentID: s.agentID, generation: legacyGeneration, offset: end}.String())
}

// upstreamFailed ends the stream after the agent request broke: an error
// event, then the connection closes. A client that left is not written to.
func (s *session) upstreamFailed(ctx context.Context, err error) string {
	if ctx.Err() != nil {
		return "client-gone"
	}
	var reason string
	switch {
	case errors.Is(err, agentclient.ErrIncompatible):
		s.errorEvent(codeAgentIncompatible, "The agent sent more than this dashboard accepts in one event.")
		reason = "agent-incompatible"
	case errors.Is(err, agentclient.ErrIdleTimeout):
		s.errorEvent(codeAgentUnreachable, "The agent stopped sending.")
		reason = "agent-idle"
	case errors.Is(err, io.EOF):
		s.errorEvent(codeAgentUnreachable, "The agent closed the stream.")
		reason = "agent-closed"
	default:
		s.errorEvent(codeAgentUnreachable, "The connection to the agent broke.")
		reason = "agent-broken"
	}
	_ = s.flush()
	return reason
}

// --- events -------------------------------------------------------------

type logSource struct {
	ID         string `json:"id"`
	Path       string `json:"path"`
	Generation int64  `json:"generation"`
}

type logEvent struct {
	Seq     int64     `json:"seq"`
	AgentID string    `json:"agentId"`
	Source  logSource `json:"source"`
	Offset  int64     `json:"offset"`
	Record  logRecord `json:"record"`
}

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

func (s *session) checkpoint(id string) {
	s.frame("checkpoint", id, checkpointEvent{
		Seq: s.seq, Cursor: id, AgentID: s.agentID, At: apitime.New(s.now().UTC().Truncate(time.Millisecond)),
	})
}

func (s *session) end(reason string) {
	retry := retryAfter.Milliseconds()
	ev := endEvent{Reason: reason, RetryAfterMs: &retry}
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
	buf := make([]byte, 0, len(b)+len(id)+len(event)+24)
	if id != "" {
		buf = append(buf, "id: "...)
		buf = append(buf, id...)
		buf = append(buf, '\n')
		s.lastID = id
	}
	buf = append(buf, "event: "...)
	buf = append(buf, event...)
	buf = append(buf, "\ndata: "...)
	buf = append(buf, b...)
	buf = append(buf, "\n\n"...)
	_, _ = s.w.Write(buf)
	s.wrote = true
}

func (s *session) comment(text string) {
	_, _ = io.WriteString(s.w, ": "+text+"\n\n")
}

// flush sends what was written. An error means the client is gone.
func (s *session) flush() error {
	return s.rc.Flush()
}
