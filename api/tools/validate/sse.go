// Package validate checks the stream fixtures in api/fixtures/stream against
// the event schemas in api/events and the stream rules in api/README.md.
package validate

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// Frame is one dispatched server-sent event.
type Frame struct {
	// Event is the event name, or "message" when the frame names none.
	Event string
	// ID is the value of the frame's own id field; HasID reports whether the
	// frame had one. The resume position is never inherited from an earlier
	// frame here, because the stream rules require each frame to carry it.
	ID    string
	HasID bool
	// Data is the data buffer with its final line feed removed.
	Data string
	// DataLines counts the data fields of the frame.
	DataLines int
}

// Decoder parses an event stream fed in chunks of any size, following the
// event-stream interpretation rules of the HTML standard: lines end in CRLF,
// LF or CR, a line starting with a colon is a comment, a field name is
// everything before the first colon, one space after the colon is dropped,
// and a blank line dispatches the frame unless it has no data.
type Decoder struct {
	line    []byte
	afterCR bool
	started bool
	event   string
	data    strings.Builder
	lines   int
	id      string
	hasID   bool
	frames  []Frame
	inFrame bool
}

// Feed decodes the next chunk and returns the frames it completed.
func (d *Decoder) Feed(p []byte) []Frame {
	if !d.started && len(p) > 0 {
		d.started = true
		p = bytes.TrimPrefix(p, []byte("\uFEFF"))
	}
	for _, b := range p {
		switch {
		case d.afterCR && b == '\n':
			d.afterCR = false
		case b == '\r':
			d.afterCR = true
			d.endLine()
		case b == '\n':
			d.afterCR = false
			d.endLine()
		default:
			d.afterCR = false
			d.line = append(d.line, b)
		}
	}
	out := d.frames
	d.frames = nil
	return out
}

// Close reports an error when the stream ended inside a frame: a server
// always ends a frame with a blank line, so a frame cut off at the end was
// never delivered.
func (d *Decoder) Close() error {
	if len(d.line) > 0 || d.inFrame {
		return errors.New("the stream ends inside a frame (no blank line after its last field)")
	}
	return nil
}

func (d *Decoder) endLine() {
	line := string(d.line)
	d.line = d.line[:0]
	if line == "" {
		d.dispatch()
		return
	}
	d.inFrame = true
	if strings.HasPrefix(line, ":") {
		return
	}
	field, value, _ := strings.Cut(line, ":")
	value = strings.TrimPrefix(value, " ")
	switch field {
	case "event":
		d.event = value
	case "data":
		d.data.WriteString(value)
		d.data.WriteByte('\n')
		d.lines++
	case "id":
		if !strings.ContainsRune(value, 0) {
			d.id, d.hasID = value, true
		}
	}
}

func (d *Decoder) dispatch() {
	defer func() {
		d.event, d.id, d.hasID, d.lines, d.inFrame = "", "", false, 0, false
		d.data.Reset()
	}()
	if d.lines == 0 {
		return
	}
	event := d.event
	if event == "" {
		event = "message"
	}
	d.frames = append(d.frames, Frame{
		Event:     event,
		ID:        d.id,
		HasID:     d.hasID,
		Data:      strings.TrimSuffix(d.data.String(), "\n"),
		DataLines: d.lines,
	})
}

// Decode parses a whole stream body.
func Decode(body []byte) ([]Frame, error) {
	var d Decoder
	frames := d.Feed(body)
	return frames, d.Close()
}

// DecodeChunks parses a stream body fed in the given pieces.
func DecodeChunks(chunks ...[]byte) ([]Frame, error) {
	var d Decoder
	var frames []Frame
	for _, c := range chunks {
		frames = append(frames, d.Feed(c)...)
	}
	return frames, d.Close()
}

// Response is a fixture: an HTTP response as a client receives it.
type Response struct {
	Status int
	Header http.Header
	Body   []byte
}

// ParseResponse reads a fixture file: a status line, header lines, a blank
// line and the body, as in HTTP/1.1.
func ParseResponse(raw []byte) (*Response, error) {
	resp, err := http.ReadResponse(bufio.NewReader(bytes.NewReader(raw)), nil)
	if err != nil {
		return nil, fmt.Errorf("read the status line and headers: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read the body: %w", err)
	}
	return &Response{Status: resp.StatusCode, Header: resp.Header, Body: body}, nil
}
