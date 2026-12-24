package routes

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/utils"
	"github.com/hhftechnology/traefik-log-dashboard/agent/pkg/logs"
)

// The agent's v1 log pages (T11.5). The dashboard is their one caller: it
// checks who may read which agent, then calls these with the agent
// credential, and binds the cursors it hands out to the agent and the
// resource. These routes never take a host path from the caller and never
// move the shared v3 tracked position.

// Page bounds.
const (
	pageDefaultLimit = 100
	pageMaxLimit     = 1000
	// A page stops scanning after this many bytes or lines, so a filter
	// that matches nothing can't hold the agent; the page then carries a
	// cursor to go on from where the scan stopped.
	pageMaxScanBytes = 32 << 20
	pageMaxScanLines = 250_000
	// pageDefaultWindow is the interval when from is not given.
	pageDefaultWindow = time.Hour
	// pageOrderSlack: records are written in completion order but carry
	// their start time, so the scan goes on this far past from before it
	// ends.
	pageOrderSlack = 5 * time.Minute
)

// Page cursor kinds; a cursor of one kind is refused by another route.
const (
	cursorKindAccess byte = 'a'
	cursorKindError  byte = 'e'
	cursorKindFile   byte = 'f'
	cursorKindRecord byte = 'r'
)

const pageCursorVersion = 2

// errPageCursor is a cursor this agent did not issue for this route.
var errPageCursor = errors.New("not a page cursor of this route")

// pageCursor is a position in one file generation: the file's device and
// inode, a fingerprint of its start, and an offset in it. Base64url of
//
//	version | kind | device | inode | head | offset (uvarints) | MAC (16)
//
// with the MAC under the agent's cursor key in its own domain, so a stream
// cursor is never a page cursor.
type pageCursor struct {
	kind   byte
	dev    uint64
	ino    uint64
	head   uint32
	offset int64
}

// headBytes is how much of a file's start its fingerprint covers. A cursor
// carries it, so a file replaced under a reused inode is not taken for the
// one the cursor was issued for.
const headBytes = 256

// fileHead returns the CRC-32 of the first headBytes of f.
func fileHead(f io.ReaderAt) uint32 {
	var b [headBytes]byte
	n, _ := f.ReadAt(b[:], 0)
	return crc32.ChecksumIEEE(b[:n])
}

func (s cursorSigner) pageMAC(payload []byte) []byte {
	m := hmac.New(sha256.New, s.key)
	m.Write([]byte("tld-page-cursor\x00"))
	m.Write([]byte(s.agentID))
	m.Write([]byte{0})
	m.Write(payload)
	return m.Sum(nil)[:cursorMACBytes]
}

func (s cursorSigner) encodePage(c pageCursor) string {
	b := []byte{pageCursorVersion, c.kind}
	b = binary.AppendUvarint(b, c.dev)
	b = binary.AppendUvarint(b, c.ino)
	b = binary.AppendUvarint(b, uint64(c.head))
	b = binary.AppendUvarint(b, uint64(c.offset)) //nolint:gosec // never negative
	b = append(b, s.pageMAC(b)...)
	return base64.RawURLEncoding.EncodeToString(b)
}

func (s cursorSigner) decodePage(text string, kind byte) (pageCursor, error) {
	if text == "" || len(text) > 1024 {
		return pageCursor{}, errPageCursor
	}
	raw, err := base64.RawURLEncoding.DecodeString(text)
	if err != nil || len(raw) < 2+cursorMACBytes || raw[0] != pageCursorVersion || raw[1] != kind {
		return pageCursor{}, errPageCursor
	}
	payload, sum := raw[:len(raw)-cursorMACBytes], raw[len(raw)-cursorMACBytes:]
	if !hmac.Equal(sum, s.pageMAC(payload)) {
		return pageCursor{}, errPageCursor
	}
	r := bytes.NewReader(payload[2:])
	dev, err1 := binary.ReadUvarint(r)
	ino, err2 := binary.ReadUvarint(r)
	head, err3 := binary.ReadUvarint(r)
	off, err4 := binary.ReadUvarint(r)
	if err1 != nil || err2 != nil || err3 != nil || err4 != nil || r.Len() != 0 || off > 1<<62 || head > 1<<32-1 {
		return pageCursor{}, errPageCursor
	}
	return pageCursor{kind: kind, dev: dev, ino: ino, head: uint32(head), offset: int64(off)}, nil //nolint:gosec // bounded above
}

// --- wire types -------------------------------------------------------------

// accessItemV1 is one access record of a page, the contract's
// AccessLogRecord less countryCode, which the dashboard fills.
type accessItemV1 struct {
	ID         string  `json:"id"`
	Time       string  `json:"time"`
	ClientIP   *string `json:"clientIp"`
	Method     *string `json:"method"`
	Host       *string `json:"host"`
	Path       *string `json:"path"`
	Status     *int    `json:"status"`
	DurationMs *int64  `json:"durationMs"`
	SizeBytes  *int64  `json:"sizeBytes"`
	Service    *string `json:"service"`
	Router     *string `json:"router"`
	EntryPoint *string `json:"entryPoint"`
}

// errorItemV1 is the contract's ErrorLogRecord.
type errorItemV1 struct {
	Time    string  `json:"time"`
	Level   string  `json:"level"`
	Message string  `json:"message"`
	Source  *string `json:"source"`
}

type pageV1[T any] struct {
	Items      []T     `json:"items"`
	NextCursor *string `json:"nextCursor"`
}

// --- query parsing ----------------------------------------------------------

var (
	statusFilter = regexp.MustCompile(`^[1-5]([0-9]{2}|xx)$`)
	methods      = map[string]bool{"GET": true, "HEAD": true, "POST": true, "PUT": true, "PATCH": true,
		"DELETE": true, "OPTIONS": true, "CONNECT": true, "TRACE": true}
	levelRank = map[string]int{"debug": 1, "info": 2, "warn": 3, "error": 4, "fatal": 5, "panic": 6}
)

// pageQuery is a validated page request.
type pageQuery struct {
	limit    int
	cursor   string
	from, to time.Time

	status     string
	method     string
	host       string
	service    string
	router     string
	pathPrefix string
	minLevel   int
}

// queryError is a parameter the caller got wrong.
type queryError struct{ msg string }

func (e queryError) Error() string { return e.msg }

// parsePageQuery reads the parameters allowed, refusing any other one, a
// repeated one and a value out of bounds. allowed names the filters of the
// route beyond limit, cursor, from and to.
func parsePageQuery(q url.Values, allowed ...string) (pageQuery, error) {
	known := map[string]bool{"limit": true, "cursor": true, "from": true, "to": true}
	for _, a := range allowed {
		known[a] = true
	}
	for k, v := range q {
		if !known[k] {
			return pageQuery{}, queryError{fmt.Sprintf("unknown parameter %q", k)}
		}
		if len(v) != 1 {
			return pageQuery{}, queryError{fmt.Sprintf("parameter %q is repeated", k)}
		}
	}
	p := pageQuery{limit: pageDefaultLimit, cursor: q.Get("cursor")}
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > pageMaxLimit {
			return pageQuery{}, queryError{fmt.Sprintf("limit must be 1 to %d", pageMaxLimit)}
		}
		p.limit = n
	}
	var err error
	p.to = time.Now().UTC()
	if v := q.Get("to"); v != "" {
		if p.to, err = time.Parse(time.RFC3339Nano, v); err != nil {
			return pageQuery{}, queryError{"to must be an RFC 3339 time"}
		}
	}
	p.from = p.to.Add(-pageDefaultWindow)
	if v := q.Get("from"); v != "" {
		if p.from, err = time.Parse(time.RFC3339Nano, v); err != nil {
			return pageQuery{}, queryError{"from must be an RFC 3339 time"}
		}
	}
	if !p.from.Before(p.to) {
		return pageQuery{}, queryError{"from must be before to"}
	}
	str := func(name string, max int) (string, error) {
		v := q.Get(name)
		if len(v) > max {
			return "", queryError{fmt.Sprintf("%s is longer than %d bytes", name, max)}
		}
		return v, nil
	}
	if p.status = q.Get("status"); p.status != "" && !statusFilter.MatchString(p.status) {
		return pageQuery{}, queryError{"status must be a code such as 404 or a class such as 5xx"}
	}
	if p.method = q.Get("method"); p.method != "" && !methods[p.method] {
		return pageQuery{}, queryError{"method is not a request method"}
	}
	if p.host, err = str("host", 253); err != nil {
		return pageQuery{}, err
	}
	if p.service, err = str("service", 256); err != nil {
		return pageQuery{}, err
	}
	if p.router, err = str("router", 256); err != nil {
		return pageQuery{}, err
	}
	if p.pathPrefix, err = str("pathPrefix", 2048); err != nil {
		return pageQuery{}, err
	}
	if p.pathPrefix != "" && !strings.HasPrefix(p.pathPrefix, "/") {
		return pageQuery{}, queryError{"pathPrefix must start with /"}
	}
	if v := q.Get("level"); v != "" {
		if p.minLevel = levelRank[v]; p.minLevel == 0 {
			return pageQuery{}, queryError{"level must be debug, info, warn, error, fatal or panic"}
		}
	}
	return p, nil
}

// --- files ------------------------------------------------------------------

// pageFile is one followed file, as stat found it.
type pageFile struct {
	path string
	dev  uint64
	ino  uint64
	size int64
	mod  time.Time
}

// head opens the file and returns its fingerprint, 0 when it can't be read.
func (f pageFile) head() uint32 {
	fh, err := os.Open(f.path) // read-only
	if err != nil {
		return 0
	}
	defer func() { _ = fh.Close() }()
	return fileHead(fh)
}

// pageFiles lists the followed files of paths, newest change first.
func pageFiles(paths []string, maxFiles int) []pageFile {
	var out []pageFile
	for _, p := range logs.FollowedFiles(paths, maxFiles) {
		fi, err := os.Stat(p)
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		src := logs.SourceOf(fi)
		out = append(out, pageFile{path: p, dev: src.Device, ino: src.Inode, size: fi.Size(), mod: fi.ModTime()})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].mod.Equal(out[j].mod) {
			return out[i].mod.After(out[j].mod)
		}
		return out[i].path < out[j].path
	})
	return out
}

// errCursorGone means the file or the place a cursor named is gone.
var errCursorGone = errors.New("cursor's file is gone")

// pageScan reads files newest first, within a scan budget.
type pageScan struct {
	signer cursorSigner
	kind   byte
	files  []pageFile

	scannedBytes int64
	scannedLines int
}

// run scans from the cursor c (nil: the newest end) and calls visit for
// each line. visit returns more=false once the page is full, and stop=true
// to end the scan with no next page. run returns where a next page starts,
// nil at the end.
func (s *pageScan) run(c *pageCursor, visit func(f pageFile, line []byte, start int64) (more, stop bool)) (*string, error) {
	first, end := 0, int64(-1)
	if c != nil {
		first = -1
		for i, f := range s.files {
			if f.dev == c.dev && f.ino == c.ino && f.head() == c.head {
				first, end = i, c.offset
				break
			}
		}
		if first < 0 || end > s.files[first].size {
			return nil, errCursorGone
		}
	}
	for i := first; i < len(s.files); i++ {
		f := s.files[i]
		fh, err := os.Open(f.path) // read-only
		if err != nil {
			continue // removed meanwhile
		}
		from := end
		if i != first || from < 0 {
			if from, err = logs.LiveBoundary(fh, f.size); err != nil {
				_ = fh.Close()
				return nil, err
			}
		}
		stopped := false
		head := fileHead(fh)
		resume, err := logs.ScanBackward(fh, from, 0, func(line []byte, start int64) bool {
			if s.scannedBytes >= pageMaxScanBytes || s.scannedLines >= pageMaxScanLines {
				return false
			}
			s.scannedBytes += int64(len(line)) + 1
			s.scannedLines++
			more, stop := visit(f, line, start)
			if stop {
				stopped = true
				return false
			}
			return more
		})
		_ = fh.Close()
		if err != nil {
			return nil, err
		}
		switch {
		case stopped:
			return nil, nil
		case resume > 0:
			// Full page or scan budget used up (a line stopped the scan,
			// so resume is past it): go on from here.
			next := s.signer.encodePage(pageCursor{kind: s.kind, dev: f.dev, ino: f.ino, head: head, offset: resume})
			return &next, nil
		}
		end = -1
	}
	return nil, nil
}

// --- access -----------------------------------------------------------------

// HandleV1AccessLogs serves GET /api/v1/logs/access: access records, newest
// first, filtered and paged by cursor.
func (h *Handler) HandleV1AccessLogs(w http.ResponseWriter, r *http.Request) {
	reqID := newRequestID()
	q, err := parsePageQuery(r.URL.Query(), "status", "method", "host", "service", "router", "pathPrefix")
	if err != nil {
		writeV1Error(w, http.StatusBadRequest, "validation_failed", err.Error(), reqID)
		return
	}
	signer := h.streamSigner()
	var c *pageCursor
	if q.cursor != "" {
		pc, err := signer.decodePage(q.cursor, cursorKindAccess)
		if err != nil {
			writeV1Error(w, http.StatusBadRequest, "cursor_invalid", "The cursor was not issued by this agent for access records.", reqID)
			return
		}
		c = &pc
	}
	scan := &pageScan{signer: signer, kind: cursorKindAccess, files: pageFiles(h.config.AccessPaths(), h.config.FollowMaxFiles)}
	opts := logs.DefaultParseOptions()
	items := make([]accessItemV1, 0, min(q.limit, 128))
	oldest := q.from.Add(-pageOrderSlack)
	next, err := scan.run(c, func(f pageFile, line []byte, start int64) (bool, bool) {
		if len(items) == q.limit {
			return false, false
		}
		rec, err := logs.ParseRecordWithOptions(string(line), opts)
		if err != nil || rec == nil || rec.Kind != logs.KindAccess || rec.StartUTC.IsZero() {
			return true, false
		}
		t := rec.StartUTC
		switch {
		case t.Before(oldest):
			return false, true
		case t.Before(q.from) || !t.Before(q.to):
			return true, false
		}
		item := accessItem(rec)
		if !q.matches(item) {
			return true, false
		}
		item.ID = signer.encodePage(pageCursor{kind: cursorKindRecord, dev: f.dev, ino: f.ino, offset: start})
		items = append(items, item)
		return true, false
	})
	if h.pageFailed(w, err, reqID) {
		return
	}
	writePage(w, pageV1[accessItemV1]{Items: items, NextCursor: next})
}

// matches applies the access filters.
func (q pageQuery) matches(it accessItemV1) bool {
	eq := func(want string, got *string) bool { return want == "" || (got != nil && *got == want) }
	if !eq(q.method, it.Method) || !eq(q.host, it.Host) || !eq(q.service, it.Service) || !eq(q.router, it.Router) {
		return false
	}
	if q.pathPrefix != "" && (it.Path == nil || !strings.HasPrefix(*it.Path, q.pathPrefix)) {
		return false
	}
	if q.status != "" {
		if it.Status == nil {
			return false
		}
		s := strconv.Itoa(*it.Status)
		if strings.HasSuffix(q.status, "xx") {
			return s[0] == q.status[0]
		}
		return s == q.status
	}
	return true
}

// accessItem is a record's page form: the path without its query string,
// the selected client address, durations in milliseconds, a status only
// when it is a real one.
func accessItem(rec *logs.Record) accessItemV1 {
	it := accessItemV1{
		Time:       rec.StartUTC.UTC().Format(contractTime),
		Method:     nonEmptyPtr(rec.RequestMethod),
		Host:       nonEmptyPtr(rec.RequestHost),
		Service:    nonEmptyPtr(rec.ServiceName),
		Router:     nonEmptyPtr(rec.RouterName),
		EntryPoint: nonEmptyPtr(rec.EntryPointName),
	}
	if rec.ClientIP.IsValid() {
		ip := rec.ClientIP.Unmap().String()
		it.ClientIP = &ip
	}
	if rec.RequestPath != nil {
		p, _, _ := strings.Cut(*rec.RequestPath, "?")
		if p != "" {
			it.Path = &p
		}
	}
	if s := rec.DownstreamStatus; s != nil && *s >= 100 && *s <= 599 {
		v := *s
		it.Status = &v
	}
	if d := rec.DurationNs; d != nil && *d >= 0 {
		v := *d / int64(time.Millisecond)
		it.DurationMs = &v
	}
	if b := rec.DownstreamContentSize; b != nil && *b >= 0 {
		v := *b
		it.SizeBytes = &v
	}
	return it
}

// contractTime is RFC 3339 in UTC with three fraction digits.
const contractTime = "2006-01-02T15:04:05.000Z"

func nonEmptyPtr(s *string) *string {
	if s == nil || *s == "" {
		return nil
	}
	v := *s
	return &v
}

// --- errors -----------------------------------------------------------------

// HandleV1ErrorLogs serves GET /api/v1/logs/error: Traefik's own log
// records, newest first, from the lowest level asked for.
func (h *Handler) HandleV1ErrorLogs(w http.ResponseWriter, r *http.Request) {
	reqID := newRequestID()
	q, err := parsePageQuery(r.URL.Query(), "level")
	if err != nil {
		writeV1Error(w, http.StatusBadRequest, "validation_failed", err.Error(), reqID)
		return
	}
	signer := h.streamSigner()
	var c *pageCursor
	if q.cursor != "" {
		pc, err := signer.decodePage(q.cursor, cursorKindError)
		if err != nil {
			writeV1Error(w, http.StatusBadRequest, "cursor_invalid", "The cursor was not issued by this agent for error records.", reqID)
			return
		}
		c = &pc
	}
	scan := &pageScan{signer: signer, kind: cursorKindError, files: pageFiles(h.config.ErrorPaths(), h.config.FollowMaxFiles)}
	opts := logs.DefaultParseOptions()
	items := make([]errorItemV1, 0, min(q.limit, 128))
	oldest := q.from.Add(-pageOrderSlack)
	next, err := scan.run(c, func(_ pageFile, line []byte, _ int64) (bool, bool) {
		if len(items) == q.limit {
			return false, false
		}
		rec, err := logs.ParseRecordWithOptions(string(line), opts)
		if err != nil || rec == nil || rec.Kind != logs.KindError || rec.Error == nil || rec.StartUTC.IsZero() {
			return true, false
		}
		t := rec.StartUTC
		switch {
		case t.Before(oldest):
			return false, true
		case t.Before(q.from) || !t.Before(q.to):
			return true, false
		}
		it := errorItem(rec)
		if q.minLevel > 0 && levelRank[it.Level] < q.minLevel {
			return true, false
		}
		items = append(items, it)
		return true, false
	})
	if h.pageFailed(w, err, reqID) {
		return
	}
	writePage(w, pageV1[errorItemV1]{Items: items, NextCursor: next})
}

// errorSourceFields are the fields that name the component that logged a
// line, in the order they are looked for.
var errorSourceFields = []string{"module", "providerName", "middlewareName", "routerName", "serviceName", "entryPointName"}

// errorLevels maps the levels Traefik writes to the contract's.
var errorLevels = map[string]string{
	"trace": "debug", "debug": "debug", "info": "info", "warn": "warn", "warning": "warn",
	"error": "error", "fatal": "fatal", "panic": "panic",
}

func errorItem(rec *logs.Record) errorItemV1 {
	it := errorItemV1{Time: rec.StartUTC.UTC().Format(contractTime), Level: "unknown", Message: rec.Error.Message}
	if l, ok := errorLevels[strings.ToLower(rec.Error.Level)]; ok {
		it.Level = l
	}
	for _, k := range errorSourceFields {
		if v := rec.Error.Fields[k]; v != "" {
			it.Source = &v
			break
		}
	}
	return it
}

// --- shared -----------------------------------------------------------------

// pageFailed answers a scan error and reports whether there was one.
func (h *Handler) pageFailed(w http.ResponseWriter, err error, reqID string) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, errCursorGone):
		writeV1Error(w, http.StatusConflict, "cursor_expired", "The cursor's log file is gone or was truncated; start again without it.", reqID)
	default:
		writeV1Error(w, http.StatusInternalServerError, "internal", "The log could not be read.", reqID)
	}
	return true
}

func writePage[T any](w http.ResponseWriter, p pageV1[T]) {
	w.Header().Set("Cache-Control", "no-store")
	utils.RespondJSON(w, http.StatusOK, p)
}
