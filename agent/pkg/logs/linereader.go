package logs

import (
	"bytes"
	"errors"
	"io"
	"sync/atomic"
)

// DefaultMaxLineBytes is the longest line the readers pass to the parser, not
// counting its line ending. Longer lines are skipped and counted.
const DefaultMaxLineBytes = 64 * 1024

// minLineBuffer keeps small limits (tests) from reading a few bytes at a time.
const minLineBuffer = 4096

var maxLineBytes atomic.Int64

func init() { maxLineBytes.Store(DefaultMaxLineBytes) }

// SetMaxLineBytes sets the line limit for the readers; n <= 0 restores the default.
func SetMaxLineBytes(n int) {
	if n <= 0 {
		n = DefaultMaxLineBytes
	}
	maxLineBytes.Store(int64(n))
}

// MaxLineBytes returns the line limit the readers use.
func MaxLineBytes() int { return int(maxLineBytes.Load()) }

// Line is one complete line read from a file.
type Line struct {
	// Text is the line without its "\n" or "\r\n" ending. Bytes are kept as
	// they are, invalid UTF-8 included.
	Text string
	// Offset is where the line starts in the file.
	Offset int64
	// Length counts the line's bytes in the file, its ending included.
	Length int64
}

// LineReader reads complete lines and keeps exact file offsets. A last line
// without "\n" is not returned and not consumed: Committed stays at its start,
// so a reader that tails the file reads it again once it is complete. Lines
// longer than the limit are skipped and counted, never cut.
type LineReader struct {
	r   io.Reader
	max int
	buf []byte
	// buf[start:end] holds unread bytes; bufOffset is the file offset of buf[start].
	start, end int
	bufOffset  int64
	// committed is the offset just past the last line returned or skipped.
	committed int64
	// skipping is set while the reader discards an over-long line that
	// started at skipStart.
	skipping  bool
	skipStart int64
	err       error
	empty     int
	// Oversized counts the lines skipped for length.
	Oversized int
}

// NewLineReader reads r, whose first byte sits at offset in the file. max <= 0
// uses MaxLineBytes.
func NewLineReader(r io.Reader, offset int64, max int) *LineReader {
	if max <= 0 {
		max = MaxLineBytes()
	}
	size := max + 2 // the longest line allowed plus "\r\n"
	if size < minLineBuffer {
		size = minLineBuffer
	}
	return &LineReader{r: r, max: max, buf: make([]byte, size), bufOffset: offset, committed: offset}
}

// Committed returns the offset of the first byte not yet consumed: after the
// last complete line, or the start of an incomplete last line.
func (lr *LineReader) Committed() int64 { return lr.committed }

// Next returns the next complete line. It returns io.EOF when no complete
// line is left, and the reader's own error if reading fails.
func (lr *LineReader) Next() (Line, error) {
	for {
		if i := bytes.IndexByte(lr.buf[lr.start:lr.end], '\n'); i >= 0 {
			lineStart := lr.bufOffset
			if lr.skipping {
				lineStart = lr.skipStart
			}
			raw := lr.buf[lr.start : lr.start+i]
			n := int64(i + 1)
			lr.start += i + 1
			lr.bufOffset += n
			lr.committed = lr.bufOffset
			if lr.skipping {
				lr.skipping = false
				lr.skip()
				continue
			}
			raw = bytes.TrimSuffix(raw, []byte{'\r'})
			if len(raw) > lr.max {
				lr.skip()
				continue
			}
			return Line{Text: string(raw), Offset: lineStart, Length: lr.committed - lineStart}, nil
		}

		// No newline in the window.
		if lr.end-lr.start == len(lr.buf) {
			// The window is full: the line cannot fit. Drop what is held and
			// keep reading until its end.
			if !lr.skipping {
				lr.skipping = true
				lr.skipStart = lr.bufOffset
			}
			lr.bufOffset += int64(lr.end - lr.start)
			lr.start, lr.end = 0, 0
		}
		if lr.err != nil {
			if errors.Is(lr.err, io.EOF) {
				return Line{}, io.EOF
			}
			return Line{}, lr.err
		}
		if lr.start > 0 {
			lr.end = copy(lr.buf, lr.buf[lr.start:lr.end])
			lr.start = 0
		}
		n, err := lr.r.Read(lr.buf[lr.end:])
		lr.end += n
		switch {
		case err != nil:
			lr.err = err
		case n == 0:
			lr.empty++
			if lr.empty > 100 {
				lr.err = io.ErrNoProgress
			}
		default:
			lr.empty = 0
		}
	}
}

func (lr *LineReader) skip() {
	lr.Oversized++
	parseCounters.oversizedLines.Add(1)
}
