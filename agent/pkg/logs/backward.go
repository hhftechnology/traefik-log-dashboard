package logs

import (
	"bytes"
	"io"
)

// ScanBackward calls fn for each complete line of f that ends at or before
// end, newest first, with the line's bytes (without "\n" or a trailing
// "\r") and the offset it starts at. end must follow a "\n" (LiveBoundary)
// or be 0. Blank lines and lines over maxLine bytes (MaxLineBytes when <= 0)
// are skipped, as the line reader skips them. The bytes passed to fn are
// only valid during the call.
//
// When fn returns false the scan stops before that line, and resume is the
// offset just past it: a later scan from resume starts with the same line.
// When the start of the file is reached, resume is 0. Memory stays at one
// chunk and one line whatever the file's size.
func ScanBackward(f io.ReaderAt, end int64, maxLine int, fn func(line []byte, start int64) bool) (resume int64, err error) {
	if end <= 0 {
		return 0, nil
	}
	if maxLine <= 0 {
		maxLine = MaxLineBytes()
	}
	buf := make([]byte, historyChunkBytes)
	var long []byte
	// visit hands one line, [start, lineEnd) with its "\n" at lineEnd-1,
	// to fn. chunk holds [lo, lo+len(chunk)).
	visit := func(start, lineEnd, lo int64, chunk []byte) (bool, error) {
		n := lineEnd - 1 - start
		if n <= 0 || n > int64(maxLine)+1 {
			return true, nil
		}
		var line []byte
		if start >= lo && lineEnd-1 <= lo+int64(len(chunk)) {
			line = chunk[start-lo : lineEnd-1-lo]
		} else {
			if cap(long) < int(n) {
				long = make([]byte, n)
			}
			line = long[:n]
			if err := readFull(f, line, start); err != nil {
				return false, err
			}
		}
		line = bytes.TrimSuffix(line, []byte{'\r'})
		if len(line) == 0 || len(line) > maxLine {
			return true, nil
		}
		return fn(line, start), nil
	}
	cur := end // end of the line being looked at, just past its "\n"
	pos := end - 1
	for pos > 0 {
		lo := max(pos-int64(len(buf)), 0)
		chunk := buf[:pos-lo]
		if err := readFull(f, chunk, lo); err != nil {
			return cur, err
		}
		for i := len(chunk) - 1; i >= 0; i-- {
			if chunk[i] != '\n' {
				continue
			}
			start := lo + int64(i) + 1
			more, err := visit(start, cur, lo, chunk)
			if err != nil {
				return cur, err
			}
			if !more {
				return cur, nil
			}
			cur = start
		}
		pos = lo
	}
	// The first line of the file starts at 0.
	more, err := visit(0, cur, 0, nil)
	if err != nil {
		return cur, err
	}
	if !more {
		return cur, nil
	}
	return 0, nil
}
