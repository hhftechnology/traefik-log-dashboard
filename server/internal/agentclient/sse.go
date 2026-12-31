package agentclient

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"strings"
)

// Limits of one server-sent event stream. A Traefik access log line is at
// most 64 KiB on the agent; the JSON the agent sends for it is larger, so a
// line may hold up to 1 MiB and a frame up to 4 MiB.
const (
	DefaultMaxLineBytes  = 1 << 20
	DefaultMaxFrameBytes = 4 << 20
)

// Errors of a stream that breaks the limits.
var (
	ErrLineTooLong   = errors.New("event stream line is longer than the limit")
	ErrFrameTooLarge = errors.New("event stream frame is larger than the limit")
)

// Frame is one server-sent event, or one comment line when the decoder
// keeps comments.
type Frame struct {
	Event   string // the event field; "" means the default, "message"
	Data    string // data lines joined with "\n"
	ID      string // the id field of this frame
	HasID   bool
	Comment string // the text after ":" of a comment line
	comment bool
}

// IsComment reports whether f is a comment line rather than an event.
func (f Frame) IsComment() bool { return f.comment }

// Decoder reads server-sent events (the text/event-stream format of the
// HTML standard). It tolerates frames split across reads at any byte, lines
// ending in LF or CRLF, "data:" with or without the space, and fields in any
// order; it ignores unknown fields and retry. Lines and frames are bounded.
type Decoder struct {
	r        *bufio.Reader
	maxLine  int
	maxFrame int
	line     []byte

	// KeepComments makes Next return comment lines as frames, so a client
	// can see keep-alive pings and the opening comment.
	KeepComments bool
}

// NewDecoder reads frames from r. A limit of 0 or less takes the default.
func NewDecoder(r io.Reader, maxLineBytes, maxFrameBytes int) *Decoder {
	if maxLineBytes <= 0 {
		maxLineBytes = DefaultMaxLineBytes
	}
	if maxFrameBytes <= 0 {
		maxFrameBytes = DefaultMaxFrameBytes
	}
	return &Decoder{r: bufio.NewReaderSize(r, 64<<10), maxLine: maxLineBytes, maxFrame: maxFrameBytes}
}

// readLine returns the next line without its line ending.
func (d *Decoder) readLine() ([]byte, error) {
	d.line = d.line[:0]
	for {
		chunk, err := d.r.ReadSlice('\n')
		if len(d.line)+len(chunk) > d.maxLine+2 { // +2 for the CRLF
			return nil, ErrLineTooLong
		}
		d.line = append(d.line, chunk...)
		switch {
		case err == nil:
			return bytes.TrimSuffix(d.line[:len(d.line)-1], []byte("\r")), nil
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case errors.Is(err, io.EOF) && len(d.line) > 0:
			return nil, io.ErrUnexpectedEOF
		default:
			return nil, err
		}
	}
}

// Next returns the next event. It returns io.EOF when the stream ends
// between frames and io.ErrUnexpectedEOF when it ends inside one; an
// unfinished frame is dropped, as the standard asks.
func (d *Decoder) Next() (Frame, error) {
	var (
		f       Frame
		data    strings.Builder
		hasData bool
		started bool
	)
	for {
		line, err := d.readLine()
		if err != nil {
			if errors.Is(err, io.EOF) && started {
				return Frame{}, io.ErrUnexpectedEOF
			}
			return Frame{}, err
		}
		if len(line) == 0 {
			if hasData || f.Event != "" {
				f.Data = data.String()
				return f, nil
			}
			f, hasData, started = Frame{}, false, false
			data.Reset()
			continue
		}
		if line[0] == ':' {
			if d.KeepComments && !started {
				return Frame{Comment: strings.TrimPrefix(string(line[1:]), " "), comment: true}, nil
			}
			continue
		}
		started = true
		name, value, _ := bytes.Cut(line, []byte(":"))
		value = bytes.TrimPrefix(value, []byte(" "))
		switch string(name) {
		case "event":
			f.Event = string(value)
		case "data":
			if hasData {
				data.WriteByte('\n')
			}
			if data.Len()+len(value) > d.maxFrame {
				return Frame{}, ErrFrameTooLarge
			}
			data.Write(value)
			hasData = true
		case "id":
			if !bytes.ContainsRune(value, 0) {
				f.ID, f.HasID = string(value), true
			}
		}
	}
}
