package traefik

import (
	"bytes"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
)

// tailChunk is how much is read at a time, from the end of the file.
const tailChunk = 64 << 10

// tailMaxBytes bounds how much of a file one read looks at, so a log with
// enormous lines can't hold the CLI.
const tailMaxBytes = 64 << 20

// tailLines returns the last max non-empty lines of the file at path,
// oldest first. The file is opened read only and never written. A last line
// without its newline is still being written and is left out.
func tailLines(path string, max int) ([]string, error) {
	if max <= 0 {
		return nil, nil
	}
	f, err := os.Open(path) // read only
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New(path + " is not a regular file")
	}

	// Read chunks backwards until they hold max+1 newlines (max whole
	// lines after the partial first one), the start, or the byte bound.
	end := info.Size()
	pos, newlines := end, 0
	var chunks [][]byte // newest first
	for pos > 0 && end-pos < tailMaxBytes && newlines <= max {
		n := min(int64(tailChunk), pos)
		pos -= n
		chunk := make([]byte, n)
		if _, err := f.ReadAt(chunk, pos); err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		newlines += bytes.Count(chunk, []byte{'\n'})
		chunks = append(chunks, chunk)
	}
	slices.Reverse(chunks)
	buf := bytes.Join(chunks, nil) // the file from pos to end

	// Drop a partial last line, and a partial first line when the read
	// did not reach the start of the file.
	if i := bytes.LastIndexByte(buf, '\n'); i >= 0 {
		buf = buf[:i]
	} else {
		return nil, nil
	}
	if pos > 0 {
		if i := bytes.IndexByte(buf, '\n'); i >= 0 {
			buf = buf[i+1:]
		} else {
			return nil, nil
		}
	}

	var lines []string
	for _, l := range strings.Split(string(buf), "\n") {
		if l = strings.TrimRight(l, "\r"); strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) > max {
		lines = lines[len(lines)-max:]
	}
	return lines, nil
}
