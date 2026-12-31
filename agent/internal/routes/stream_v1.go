package routes

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/utils"
	"github.com/hhftechnology/traefik-log-dashboard/agent/pkg/logger"
	"github.com/hhftechnology/traefik-log-dashboard/agent/pkg/logs"
)

// v1 stream settings.
const (
	defaultHeartbeat = 15 * time.Second
	// shutdownRetryMs is how long a client waits before reconnecting after
	// the agent stopped.
	shutdownRetryMs  = 2000
	streamTimeFormat = "2006-01-02T15:04:05.000Z"
	defaultBatchCap  = 512 * 1024
)

var readerPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// Event payloads. They follow api/events (T06.3); log adds historical.
type sseSource struct {
	ID         string `json:"id"`
	Path       string `json:"path"`
	Generation int64  `json:"generation"`
}

type logEventV1 struct {
	Seq        int64          `json:"seq"`
	AgentID    string         `json:"agentId"`
	Source     sseSource      `json:"source"`
	Offset     int64          `json:"offset"`
	Historical bool           `json:"historical"`
	Record     contractRecord `json:"record"`
}

type checkpointEventV1 struct {
	Seq     int64  `json:"seq"`
	Cursor  string `json:"cursor"`
	AgentID string `json:"agentId"`
	At      string `json:"at"`
}

type gapEventV1 struct {
	Reason       string     `json:"reason"`
	AfterSeq     int64      `json:"afterSeq"`
	Source       *sseSource `json:"source"`
	From         *string    `json:"from"`
	To           *string    `json:"to"`
	SkippedBytes *int64     `json:"skippedBytes"`
	ApproxCount  *int64     `json:"approxCount"`
}

type endEventV1 struct {
	Reason       string  `json:"reason"`
	RetryAfterMs *int64  `json:"retryAfterMs"`
	ResumeCursor *string `json:"resumeCursor"`
}

type errorBodyV1 struct {
	Error     string `json:"error"`
	Message   string `json:"message"`
	RequestID string `json:"requestId"`
}

func newRequestID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "agt-" + hex.EncodeToString(b[:])
}

func writeV1Error(w http.ResponseWriter, status int, code, message, requestID string) {
	utils.RespondJSON(w, status, errorBodyV1{Error: code, Message: message, RequestID: requestID})
}

// HandleStreamLogs serves GET /api/v1/logs/stream, the agent's v1 access
// log stream, which the dashboard reads (#198, T06.3).
//
// Where it starts:
//   - reader=<name>: a named durable reader. With checkpoints it resumes from
//     them and sends no tail; without, it follows the tail rule. Its
//     progress is committed after each batch is written.
//   - Last-Event-ID, else cursor=<cursor>: resume after that cursor. A cursor
//     of another agent or of a file this agent does not follow is refused
//     with 400 cursor_invalid. One that is too old or whose file is gone
//     gets error and gap{cursor_expired}, then the tail rule.
//   - otherwise the tail rule: the live boundary of each file (its end at
//     attach time) is recorded first, then up to tail=<n> records before it
//     (TRAEFIK_LOG_DASHBOARD_HISTORY_TAIL_RECORDS) are sent oldest first with
//     historical true, then the file is followed from the boundary with
//     historical false. Each record is in exactly one part.
//
// Ad-hoc streams never move any shared position or checkpoint.
func (h *Handler) HandleStreamLogs(w http.ResponseWriter, r *http.Request) {
	reqID := newRequestID()
	w.Header().Set("X-Request-Id", reqID)
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeV1Error(w, http.StatusMethodNotAllowed, "method_not_allowed", "Use GET.", reqID)
		return
	}
	if n := h.streamClients.Add(1); n > int32(h.config.StreamMaxClients) { //nolint:gosec // a small setting
		h.streamClients.Add(-1)
		w.Header().Set("Retry-After", "5")
		writeV1Error(w, http.StatusServiceUnavailable, "client_limit", "The agent has too many open streams.", reqID)
		return
	}
	defer h.streamClients.Add(-1)
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeV1Error(w, http.StatusInternalServerError, "internal_error", "Streaming is not supported.", reqID)
		return
	}

	signer := h.streamSigner()
	s := &streamSession{h: h, w: w, flusher: flusher, reqID: reqID, signer: signer,
		positions: map[string]cursorPos{}, maxBytes: h.config.StreamMaxBytesPerBatch}
	if s.maxBytes <= 0 {
		s.maxBytes = defaultBatchCap
	}
	paths := logs.FollowedFiles(h.config.AccessPaths(), h.config.FollowMaxFiles)
	byID := map[[8]byte]string{}
	known := map[string]bool{}
	for _, p := range paths {
		byID[sourceID(p)] = p
		known[p] = true
	}

	var resume []logs.ResumePoint
	expired := false
	if reader := r.URL.Query().Get("reader"); reader != "" {
		if !readerPattern.MatchString(reader) {
			writeV1Error(w, http.StatusBadRequest, "bad_request", "reader must be 1-64 characters of a-z, 0-9 and -.", reqID)
			return
		}
		cps := h.state.Checkpoints()
		if cps == nil {
			writeV1Error(w, http.StatusServiceUnavailable, "checkpoints_unavailable", "The agent keeps no checkpoints.", reqID)
			return
		}
		if !h.lockReader(reader) {
			writeV1Error(w, http.StatusConflict, "reader_busy", "Another stream is open for this reader.", reqID)
			return
		}
		defer h.unlockReader(reader)
		list, err := cps.List(reader)
		if err != nil {
			writeV1Error(w, http.StatusServiceUnavailable, "checkpoint_corrupt", "The agent's checkpoints cannot be read.", reqID)
			return
		}
		for _, cp := range list {
			if known[cp.Source.Path] {
				rp := logs.ResumePoint{Source: cp.Source, Offset: cp.Offset}
				resume = append(resume, rp)
				s.setPosition(cp.Source, cp.Offset, signer.mark(logs.ResumeTail(rp)))
			}
		}
		s.reader = reader
	}
	if len(resume) == 0 {
		text := r.Header.Get("Last-Event-ID")
		if text == "" {
			text = r.URL.Query().Get("cursor")
		}
		if text != "" {
			c, err := signer.decode(text)
			if err != nil {
				writeV1Error(w, http.StatusBadRequest, "cursor_invalid", "The cursor was not issued by this agent.", reqID)
				return
			}
			var rps []logs.ResumePoint
			var resumed []cursorPos
			available := time.Since(c.IssuedAt) <= cursorMaxAge
			for _, p := range c.Positions {
				path, ok := byID[p.ID]
				if !ok {
					writeV1Error(w, http.StatusBadRequest, "cursor_invalid", "The cursor names a log this agent does not follow.", reqID)
					return
				}
				p.Source.Path = path
				rp := signer.resumePoint(p)
				available = available && logs.ResumeAvailable(rp)
				rps = append(rps, rp)
				if p.Mark.N == 0 {
					// A cursor of an older agent: mark its position now.
					p.Mark = signer.mark(logs.ResumeTail(rp))
				}
				resumed = append(resumed, p)
			}
			if available {
				resume = rps
				for _, p := range resumed {
					s.setPosition(p.Source, p.Offset, p.Mark)
				}
			} else {
				expired = true
			}
		}
	}

	// The live boundary is fixed before the stream answers, so every
	// record written after a client sees the answer is live, not lost
	// behind a boundary taken a moment later.
	var plan *tailPlan
	if len(resume) == 0 {
		tailN := utils.GetQueryParamIntBounded(r, "tail", h.config.HistoryTailRecords, 0, logs.MaxHistoryTailRecords)
		plan = s.planTail(paths, tailN)
		defer plan.close()
		resume = plan.resume
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	s.comment("stream opened")
	if s.flush() != nil {
		return
	}

	ctx := r.Context()
	maxDuration := time.NewTimer(time.Duration(h.config.StreamMaxDurationSec) * time.Second)
	defer maxDuration.Stop()

	if expired {
		s.event("error", "", errorBodyV1{Error: "cursor_expired", Message: "The resume position is no longer available.", RequestID: reqID})
		s.event("gap", "", gapEventV1{Reason: "cursor_expired"})
	}
	var tail []tailDone
	if plan != nil {
		var err error
		if tail, err = s.sendTail(ctx, plan); err != nil {
			if s.writeErr == nil && ctx.Err() == nil {
				s.fail(err)
			}
			return
		}
	}
	// The first checkpoint gives the client a cursor before any live record.
	s.checkpoint()
	if s.flush() != nil {
		return
	}
	for _, t := range tail {
		s.commit(t.source, t.boundary, t.records)
	}

	fl := logs.NewFollower(logs.FollowOptions{
		Paths:        h.config.AccessPaths(),
		PollInterval: h.config.FollowPollInterval,
		DrainTimeout: h.config.FollowDrainTimeout,
		MaxFiles:     h.config.FollowMaxFiles,
		BatchLines:   h.config.StreamBatchLines,
		Resume:       resume,
	})
	fctx, cancel := context.WithCancel(ctx)
	batches := make(chan logs.FollowBatch)
	done := make(chan error, 1)
	go func() {
		done <- fl.Run(fctx, func(b logs.FollowBatch) error {
			select {
			case batches <- b:
				return nil
			case <-fctx.Done():
				return fctx.Err()
			}
		})
	}()
	followerDone := false
	defer func() {
		cancel()
		if !followerDone {
			if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
				logger.Log.Printf("log stream %s: follower stopped: %v", reqID, err)
			}
		}
	}()

	heartbeat := h.heartbeat
	if heartbeat <= 0 {
		heartbeat = defaultHeartbeat
	}
	hb := time.NewTicker(heartbeat)
	defer hb.Stop()
	var baseDone <-chan struct{}
	if h.baseCtx != nil {
		baseDone = h.baseCtx.Done()
	}
	for {
		select {
		case <-baseDone:
			s.end("server_shutdown", shutdownRetryMs)
			return
		case <-ctx.Done():
			if h.baseCtx != nil && h.baseCtx.Err() != nil {
				s.end("server_shutdown", shutdownRetryMs)
			}
			return
		case <-maxDuration.C:
			s.end("timeout", 0)
			return
		case <-hb.C:
			s.comment("heartbeat")
			if s.flush() != nil {
				return
			}
		case b := <-batches:
			if s.batch(b) != nil {
				return
			}
		case err := <-done:
			followerDone = true
			if err != nil && !errors.Is(err, context.Canceled) {
				s.fail(err)
			}
			return
		}
	}
}

// streamSession is one open v1 stream.
type streamSession struct {
	h       *Handler
	w       http.ResponseWriter
	flusher http.Flusher
	reqID   string
	signer  cursorSigner
	reader  string

	seq       int64
	positions map[string]cursorPos // by path
	buf       strings.Builder
	maxBytes  int
	writeErr  error
}

// tailDone is what a durable reader commits once the tail is written.
type tailDone struct {
	source   logs.RecordSource
	boundary int64
	records  int64
}

func (s *streamSession) setPosition(src logs.RecordSource, off int64, mark cursorMark) {
	s.positions[src.Path] = cursorPos{ID: sourceID(src.Path), Source: src, Offset: off, Mark: mark}
}

func (s *streamSession) cursor() string {
	c := streamCursor{IssuedAt: time.Now()}
	for _, p := range s.positions {
		c.Positions = append(c.Positions, p)
	}
	return s.signer.encode(c)
}

// add queues a frame. A frame that would take the batch past the byte cap
// goes out in the next write instead; nothing is dropped.
func (s *streamSession) add(frame string) {
	if s.buf.Len() > 0 && s.buf.Len()+len(frame) > s.maxBytes {
		_ = s.flush()
	}
	s.buf.WriteString(frame)
}

func (s *streamSession) flush() error {
	if s.writeErr != nil {
		return s.writeErr
	}
	if s.buf.Len() > 0 {
		if _, err := s.w.Write([]byte(s.buf.String())); err != nil {
			s.writeErr = err
			return err
		}
		s.buf.Reset()
	}
	s.flusher.Flush()
	return nil
}

func (s *streamSession) comment(text string) { s.add(": " + text + "\n\n") }

func (s *streamSession) event(name, id string, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		return
	}
	var b strings.Builder
	if id != "" {
		b.WriteString("id: " + id + "\n")
	}
	b.WriteString("event: " + name + "\ndata: ")
	b.Write(data)
	b.WriteString("\n\n")
	s.add(b.String())
}

func (s *streamSession) checkpoint() {
	c := s.cursor()
	s.event("checkpoint", c, checkpointEventV1{Seq: s.seq, Cursor: c, AgentID: s.signer.agentID, At: time.Now().UTC().Format(streamTimeFormat)})
}

func (s *streamSession) end(reason string, retryMs int64) {
	ev := endEventV1{Reason: reason, RetryAfterMs: &retryMs}
	if len(s.positions) > 0 {
		c := s.cursor()
		ev.ResumeCursor = &c
	}
	s.event("end", "", ev)
	_ = s.flush()
}

// fail ends the stream after an error once the headers are out: an error
// event, then the connection closes (api/events/error.schema.json).
func (s *streamSession) fail(err error) {
	logger.Log.Printf("log stream %s: %v", s.reqID, err)
	s.event("error", "", errorBodyV1{Error: "internal_error", Message: "The agent could not read its log.", RequestID: s.reqID})
	_ = s.flush()
}

// logLine sends one line as a log event when it is an access record. id is
// the frame's resume cursor; empty means after this record.
func (s *streamSession) logLine(src logs.RecordSource, l logs.Line, historical bool, id string) {
	rec, err := logs.ParseRecord(l.Text)
	if err != nil || rec == nil {
		return
	}
	cr, ok := toContractRecord(rec)
	if !ok {
		return
	}
	if id == "" {
		s.setPosition(src, l.Offset+l.Length, s.signer.lineMark(l))
		id = s.cursor()
	}
	s.seq++
	s.event("log", id, logEventV1{
		Seq:        s.seq,
		AgentID:    s.signer.agentID,
		Source:     sseSource{ID: sourceIDString(src.Path), Path: src.Path, Generation: src.Generation},
		Offset:     l.Offset,
		Historical: historical,
		Record:     cr,
	})
}

// tailPlan is each followed file's live boundary, taken before the stream
// answers, with the history before it.
type tailPlan struct {
	windows []*logs.TailWindow
	resume  []logs.ResumePoint
}

func (p *tailPlan) close() {
	for _, w := range p.windows {
		_ = w.Close()
	}
}

// planTail records each file's live boundary and plans up to n records
// before it. Live reading starts at the boundaries.
func (s *streamSession) planTail(paths []string, n int) *tailPlan {
	p := &tailPlan{}
	for _, path := range paths {
		win, err := logs.PlanTail(path, n, 0)
		if err != nil {
			continue // missing now: followed from its start once it appears
		}
		p.windows = append(p.windows, win)
		p.resume = append(p.resume, logs.ResumePoint{Source: win.Source, Offset: win.Boundary})
		s.setPosition(win.Source, win.Boundary, s.signer.mark(win.Tail()))
	}
	return p
}

// sendTail sends the records before each boundary as historical. Every
// historical frame carries the cursor of the boundaries, so a client that
// reconnects mid-tail never gets an old record again as a live one.
func (s *streamSession) sendTail(ctx context.Context, p *tailPlan) ([]tailDone, error) {
	id := s.cursor()
	done := make([]tailDone, len(p.windows))
	for i, win := range p.windows {
		done[i] = tailDone{source: win.Source, boundary: win.Boundary}
		err := win.Each(func(l logs.Line) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			done[i].records++
			s.logLine(win.Source, l, true, id)
			return s.writeErr
		})
		if err != nil {
			return nil, err
		}
	}
	return done, nil
}

// batch sends one follower batch, then a checkpoint after it. A durable
// reader commits once the batch is written.
func (s *streamSession) batch(b logs.FollowBatch) error {
	if b.Gap != nil {
		g := gapEventV1{Reason: gapReason(b.Gap.Reason), AfterSeq: s.seq,
			Source: &sseSource{ID: sourceIDString(b.Source.Path), Path: b.Source.Path, Generation: b.Source.Generation}}
		if b.Gap.To >= b.Gap.From && b.Gap.From >= 0 {
			n := b.Gap.To - b.Gap.From
			g.SkippedBytes = &n
		}
		s.event("gap", "", g)
		return s.flush()
	}
	for _, l := range b.Lines {
		s.logLine(b.Source, l, false, "")
	}
	s.setPosition(b.Source, b.End, s.signer.mark(b.Tail))
	s.checkpoint()
	if err := s.flush(); err != nil {
		return err
	}
	s.commit(b.Source, b.End, int64(len(b.Lines)))
	return nil
}

func (s *streamSession) commit(src logs.RecordSource, off, consumed int64) {
	if s.reader == "" {
		return
	}
	if cps := s.h.state.Checkpoints(); cps != nil {
		if err := cps.Commit(s.reader, src, off, consumed); err != nil {
			logger.Log.Printf("log stream %s: checkpoint for %s not committed: %v", s.reqID, s.reader, err)
		}
	}
}

// gapReason maps the follower's gap reasons to the stream's: a file
// truncated in place (copy-truncate) or a rotated file that ended inside a
// line is "truncated"; a file replaced while no follower ran is "rotated".
func gapReason(r string) string {
	if r == logs.GapRotatedWhileStopped {
		return "rotated"
	}
	return "truncated"
}

// contractRecord is the contract's LogRecord (api/events/log.schema.json):
// every field present, unknown values null, never 0 or "".
type contractRecord struct {
	Format                 string       `json:"format"`
	Timestamp              *string      `json:"timestamp"`
	ClientHost             *string      `json:"clientHost"`
	ClientAddr             *string      `json:"clientAddr"`
	ClientPort             *int         `json:"clientPort"`
	ClientUsername         *string      `json:"clientUsername"`
	RequestMethod          *string      `json:"requestMethod"`
	RequestScheme          *string      `json:"requestScheme"`
	RequestProtocol        *string      `json:"requestProtocol"`
	RequestHost            *string      `json:"requestHost"`
	RequestPort            *int         `json:"requestPort"`
	RequestAddr            *string      `json:"requestAddr"`
	RequestPath            *string      `json:"requestPath"`
	DownstreamStatus       *int         `json:"downstreamStatus"`
	OriginStatus           *int         `json:"originStatus"`
	DurationMs             *int64       `json:"durationMs"`
	OriginDurationMs       *int64       `json:"originDurationMs"`
	OverheadMs             *int64       `json:"overheadMs"`
	RequestContentBytes    *int64       `json:"requestContentBytes"`
	OriginContentBytes     *int64       `json:"originContentBytes"`
	DownstreamContentBytes *int64       `json:"downstreamContentBytes"`
	RequestCount           *int64       `json:"requestCount"`
	RetryAttempts          *int64       `json:"retryAttempts"`
	EntryPointName         *string      `json:"entryPointName"`
	RouterName             *string      `json:"routerName"`
	ServiceName            *string      `json:"serviceName"`
	ServiceURL             *string      `json:"serviceUrl"`
	ServiceAddr            *string      `json:"serviceAddr"`
	Headers                logs.Headers `json:"headers"`
}

// toContractRecord converts an access record; Traefik's own log lines in the
// access log report false.
func toContractRecord(r *logs.Record) (contractRecord, bool) {
	switch {
	case r.Kind != logs.KindAccess:
		return contractRecord{}, false
	case r.Format != logs.FormatJSON && r.Format != logs.FormatCommon && r.Format != logs.FormatGenericCLF:
		return contractRecord{}, false
	}
	str := func(p *string) *string {
		if p == nil || *p == "" || *p == "-" {
			return nil
		}
		return p
	}
	port := func(p *int) *int {
		if p == nil || *p < 1 || *p > 65535 {
			return nil
		}
		return p
	}
	status := func(p *int) *int {
		if p == nil || *p < 0 || *p > 999 {
			return nil
		}
		return p
	}
	size := func(p *int64) *int64 {
		if p == nil || *p < 0 {
			return nil
		}
		return p
	}
	ms := func(p *int64) *int64 {
		if p == nil || *p < 0 {
			return nil
		}
		v := *p / int64(time.Millisecond)
		return &v
	}
	c := contractRecord{
		Format:                 string(r.Format),
		ClientHost:             str(r.ClientHostRaw),
		ClientAddr:             str(r.ClientAddr),
		ClientPort:             port(r.ClientPort),
		ClientUsername:         str(r.ClientUsername),
		RequestMethod:          str(r.RequestMethod),
		RequestScheme:          str(r.RequestScheme),
		RequestProtocol:        str(r.RequestProtocol),
		RequestHost:            str(r.RequestHost),
		RequestPort:            port(r.RequestPort),
		RequestAddr:            str(r.RequestAddr),
		RequestPath:            str(r.RequestPath),
		DownstreamStatus:       status(r.DownstreamStatus),
		OriginStatus:           status(r.OriginStatus),
		DurationMs:             ms(r.DurationNs),
		OriginDurationMs:       ms(r.OriginDurationNs),
		OverheadMs:             ms(r.OverheadNs),
		RequestContentBytes:    size(r.RequestContentSize),
		OriginContentBytes:     size(r.OriginContentSize),
		DownstreamContentBytes: size(r.DownstreamContentSize),
		RequestCount:           size(r.RequestCount),
		RetryAttempts:          size(r.RetryAttempts),
		EntryPointName:         str(r.EntryPointName),
		RouterName:             str(r.RouterName),
		ServiceName:            str(r.ServiceName),
		ServiceURL:             str(r.ServiceURL),
		ServiceAddr:            str(r.ServiceAddr),
		Headers:                r.Headers,
	}
	if !r.StartUTC.IsZero() {
		t := r.StartUTC.UTC().Format(streamTimeFormat)
		c.Timestamp = &t
	}
	return c, true
}
