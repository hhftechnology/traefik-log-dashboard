package routes

import (
	"compress/gzip"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/agent/internal/utils"
	"github.com/hhftechnology/traefik-log-dashboard/agent/pkg/logs"
)

// logFileName is the contract's FileNamePath pattern: a plain name, never a
// path or a dot segment.
var logFileName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,254}$`)

// maxListedFiles bounds the file listing.
const maxListedFiles = 1000

// logFileEntry is one file of the listing. path stays on the agent.
type logFileEntry struct {
	Name       string
	Kind       string // access or error
	Compressed bool
	Size       int64
	Modified   time.Time
	path       string
}

// logFileIndex lists the files of the configured error and access paths: a
// configured file, or the regular files of a configured directory. Only
// names of the contract's form are listed, each once; error paths come first,
// so a file that both name is an error log.
func (h *Handler) logFileIndex() []logFileEntry {
	var out []logFileEntry
	seen := map[string]bool{}
	add := func(path, kind string) {
		name := filepath.Base(path)
		if len(out) >= maxListedFiles || seen[name] || !logFileName.MatchString(name) {
			return
		}
		fi, err := os.Stat(path)
		if err != nil || !fi.Mode().IsRegular() {
			return
		}
		seen[name] = true
		out = append(out, logFileEntry{Name: name, Kind: kind, Compressed: strings.HasSuffix(name, ".gz"),
			Size: fi.Size(), Modified: fi.ModTime(), path: path})
	}
	walk := func(specs []string, kind string) {
		for _, spec := range specs {
			fi, err := os.Stat(spec)
			if err != nil {
				continue
			}
			if !fi.IsDir() {
				add(spec, kind)
				continue
			}
			entries, err := os.ReadDir(spec)
			if err != nil {
				continue
			}
			for _, e := range entries {
				if !e.IsDir() {
					add(filepath.Join(spec, e.Name()), kind)
				}
			}
		}
	}
	walk(h.config.ErrorPaths(), "error")
	walk(h.config.AccessPaths(), "access")
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// findLogFile returns the listed file of that name.
func (h *Handler) findLogFile(name string) (logFileEntry, bool) {
	for _, e := range h.logFileIndex() {
		if e.Name == name {
			return e, true
		}
	}
	return logFileEntry{}, false
}

// unsafeFileName reports a name that tries to leave the log directory.
func unsafeFileName(name string) bool {
	return strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") || strings.ContainsRune(name, 0)
}

type logFileV1 struct {
	Name       string `json:"name"`
	Kind       string `json:"kind"`
	Compressed bool   `json:"compressed"`
	SizeBytes  int64  `json:"sizeBytes"`
	ModifiedAt string `json:"modifiedAt"`
}

type logFileListV1 struct {
	Items          []logFileV1 `json:"items"`
	FileCount      int         `json:"fileCount"`
	TotalSizeBytes int64       `json:"totalSizeBytes"`
}

// HandleV1LogFiles serves GET /api/v1/log-files: the log files by name, with
// sizes and totals and no host paths.
func (h *Handler) HandleV1LogFiles(w http.ResponseWriter, r *http.Request) {
	if len(r.URL.Query()) > 0 {
		writeV1Error(w, http.StatusBadRequest, "validation_failed", "This operation takes no parameters.", newRequestID())
		return
	}
	list := logFileListV1{Items: []logFileV1{}}
	for _, e := range h.logFileIndex() {
		list.Items = append(list.Items, logFileV1{Name: e.Name, Kind: e.Kind, Compressed: e.Compressed,
			SizeBytes: e.Size, ModifiedAt: e.Modified.UTC().Format(contractTime)})
		list.TotalSizeBytes += e.Size
	}
	list.FileCount = len(list.Items)
	w.Header().Set("Cache-Control", "no-store")
	utils.RespondJSON(w, http.StatusOK, list)
}

// HandleV1LogFile serves GET /api/v1/log-files/{fileName}: access records of
// one listed file. A plain file is paged newest first like the access log; a
// compressed one can only be read from its start, so it is paged oldest
// first.
func (h *Handler) HandleV1LogFile(w http.ResponseWriter, r *http.Request) {
	reqID := newRequestID()
	name := r.PathValue("fileName")
	if unsafeFileName(name) || !logFileName.MatchString(name) {
		writeV1Error(w, http.StatusBadRequest, "validation_failed", "The file name must be a name from the file list.", reqID)
		return
	}
	paging := onlyPaging(r.URL.Query())
	if len(paging) != len(r.URL.Query()) {
		writeV1Error(w, http.StatusBadRequest, "validation_failed", "This operation takes cursor and limit only.", reqID)
		return
	}
	q, err := parsePageQuery(paging)
	if err != nil {
		writeV1Error(w, http.StatusBadRequest, "validation_failed", err.Error(), reqID)
		return
	}
	entry, ok := h.findLogFile(name)
	if !ok {
		writeV1Error(w, http.StatusNotFound, "not_found", "No listed log file has this name.", reqID)
		return
	}
	if entry.Kind != "access" {
		writeV1Error(w, http.StatusBadRequest, "bad_request", "This file holds Traefik's own log; read it with the error log operation.", reqID)
		return
	}
	signer := h.streamSigner()
	var c *pageCursor
	if q.cursor != "" {
		pc, err := signer.decodePage(q.cursor, cursorKindFile)
		if err != nil {
			writeV1Error(w, http.StatusBadRequest, "cursor_invalid", "The cursor was not issued by this agent for this file.", reqID)
			return
		}
		c = &pc
	}
	f, err := os.Open(entry.path) // read-only
	if err != nil {
		writeV1Error(w, http.StatusNotFound, "not_found", "The log file is gone.", reqID)
		return
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		writeV1Error(w, http.StatusInternalServerError, "internal", "The log file could not be read.", reqID)
		return
	}
	src := logs.SourceOf(fi)
	head := fileHead(f)
	if c != nil && (c.dev != src.Device || c.ino != src.Inode || c.head != head) {
		writeV1Error(w, http.StatusConflict, "cursor_expired", "The file was replaced since the cursor was issued; start again without it.", reqID)
		return
	}
	var page pageV1[accessItemV1]
	if entry.Compressed {
		page, err = h.compressedPage(f, src, head, c, q.limit)
	} else {
		page, err = h.plainPage(f, fi.Size(), src, head, c, q.limit)
	}
	if h.pageFailed(w, err, reqID) {
		return
	}
	writePage(w, page)
}

// onlyPaging keeps cursor and limit.
func onlyPaging(q map[string][]string) map[string][]string {
	out := map[string][]string{}
	for _, k := range []string{"cursor", "limit"} {
		if v, ok := q[k]; ok {
			out[k] = v
		}
	}
	return out
}

// plainPage reads a plain file newest first.
func (h *Handler) plainPage(f *os.File, size int64, src logs.RecordSource, head uint32, c *pageCursor, limit int) (pageV1[accessItemV1], error) {
	signer := h.streamSigner()
	end, err := logs.LiveBoundary(f, size)
	if err != nil {
		return pageV1[accessItemV1]{}, err
	}
	if c != nil {
		if c.offset > end {
			return pageV1[accessItemV1]{}, errCursorGone
		}
		end = c.offset
	}
	opts := logs.DefaultParseOptions()
	page := pageV1[accessItemV1]{Items: []accessItemV1{}}
	var scanned int64
	lines := 0
	resume, err := logs.ScanBackward(f, end, 0, func(line []byte, start int64) bool {
		if len(page.Items) == limit || scanned >= pageMaxScanBytes || lines >= pageMaxScanLines {
			return false
		}
		scanned += int64(len(line)) + 1
		lines++
		if it, ok := fileItem(signer, string(line), src, start, opts); ok {
			page.Items = append(page.Items, it)
		}
		return true
	})
	if err != nil {
		return page, err
	}
	if resume > 0 {
		next := signer.encodePage(pageCursor{kind: cursorKindFile, dev: src.Device, ino: src.Inode, head: head, offset: resume})
		page.NextCursor = &next
	}
	return page, nil
}

// compressedPage reads a gzip file from its start, oldest first; offsets
// count decompressed bytes.
func (h *Handler) compressedPage(f *os.File, src logs.RecordSource, head uint32, c *pageCursor, limit int) (pageV1[accessItemV1], error) {
	signer := h.streamSigner()
	page := pageV1[accessItemV1]{Items: []accessItemV1{}}
	gz, err := gzip.NewReader(f)
	if err != nil {
		return page, err
	}
	defer func() { _ = gz.Close() }()
	var offset int64
	if c != nil {
		offset = c.offset
		if n, err := io.CopyN(io.Discard, gz, offset); err != nil || n != offset {
			return page, errCursorGone
		}
	}
	opts := logs.DefaultParseOptions()
	lr := logs.NewLineReader(gz, offset, 0)
	var scanned int64
	lines := 0
	for {
		line, err := lr.Next()
		if errors.Is(err, io.EOF) {
			return page, nil
		}
		if err != nil {
			return page, err
		}
		if len(page.Items) == limit || scanned >= pageMaxScanBytes || lines >= pageMaxScanLines {
			next := signer.encodePage(pageCursor{kind: cursorKindFile, dev: src.Device, ino: src.Inode, head: head, offset: line.Offset})
			page.NextCursor = &next
			return page, nil
		}
		scanned += line.Length
		lines++
		if it, ok := fileItem(signer, line.Text, src, line.Offset, opts); ok {
			page.Items = append(page.Items, it)
		}
	}
}

// fileItem parses one line of a file into a page item; error lines and
// lines without a time are left out.
func fileItem(signer cursorSigner, line string, src logs.RecordSource, start int64, opts logs.ParseOptions) (accessItemV1, bool) {
	rec, err := logs.ParseRecordWithOptions(line, opts)
	if err != nil || rec == nil || rec.Kind != logs.KindAccess || rec.StartUTC.IsZero() {
		return accessItemV1{}, false
	}
	it := accessItem(rec)
	it.ID = signer.encodePage(pageCursor{kind: cursorKindRecord, dev: src.Device, ino: src.Inode, offset: start})
	return it, true
}
