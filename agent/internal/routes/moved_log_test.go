package routes

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/agent/pkg/logs"
)

// logDir moves one access log about and numbers its records.
type logDir struct {
	t    *testing.T
	path string
	n    int // the last record written
}

func (d *logDir) write(k int) {
	d.t.Helper()
	appendLines(d.t, d.path, d.n+1, d.n+k, 200)
	d.n += k
}

// copy writes a byte-identical copy of the log to a new file.
func (d *logDir) copy(to string) {
	d.t.Helper()
	b, err := os.ReadFile(d.path)
	if err == nil {
		err = os.WriteFile(to, b, 0o644)
	}
	if err != nil {
		d.t.Fatal(err)
	}
}

func (d *logDir) rename(from, to string) {
	d.t.Helper()
	if err := os.Rename(from, to); err != nil {
		d.t.Fatal(err)
	}
}

// resumed opens the stream after cursor and reads to the newest record. It
// fails unless the records are from to d.n, once each and without a gap,
// and returns the cursor reached and the last record's generation.
func (d *logDir) resumed(srv *streamServer, cursor string, from int) (string, int64) {
	d.t.Helper()
	cl := openStream(d.t, srv, nil, cursor)
	defer cl.close()
	fs := cl.until(hasPath(reqPath(d.n)), 5*time.Second)
	fs = append(fs, cl.until(isCheckpoint, 5*time.Second)...)
	for _, f := range fs {
		if f.Event == "gap" {
			d.t.Fatalf("gap %s", f.Data)
		}
	}
	got := logsOf(d.t, fs)
	for i, l := range got {
		if l.Path != reqPath(from+i) {
			d.t.Fatalf("got record %s, want %s", l.Path, reqPath(from+i))
		}
	}
	if len(got) != d.n-from+1 {
		d.t.Fatalf("%d records, want %d", len(got), d.n-from+1)
	}
	return last(fs).ID, got[len(got)-1].Generation
}

// TestCursorFollowsMovedLog: a client that comes back with its cursor gets
// every record written meanwhile exactly once, whatever moved the log: a
// copy to another inode with or without the old file beside it, a rename,
// or a truncate after a copy.
func TestCursorFollowsMovedLog(t *testing.T) {
	cases := []struct {
		name string
		move func(d *logDir)
		gen  int64
	}{
		{"same file", func(*logDir) {}, 1},
		{"copy in place of the file", func(d *logDir) {
			d.copy(d.path + ".new")
			d.rename(d.path+".new", d.path)
		}, 1},
		{"file kept beside its copy", func(d *logDir) {
			d.copy(d.path + ".new")
			d.rename(d.path, d.path+".orig")
			d.rename(d.path+".new", d.path)
		}, 1},
		{"unread records in both files", func(d *logDir) {
			d.write(3)
			d.copy(d.path + ".new")
			d.rename(d.path, d.path+".orig")
			d.rename(d.path+".new", d.path)
		}, 1},
		{"file written after it was copied", func(d *logDir) {
			d.write(2)
			d.copy(d.path + ".new")
			d.write(2)
			d.rename(d.path, d.path+".orig")
			d.rename(d.path+".new", d.path)
		}, 2},
		{"renamed", func(d *logDir) {
			d.write(2)
			d.rename(d.path, d.path+".1")
		}, 2},
		{"renamed and every file copied", func(d *logDir) {
			d.write(2)
			d.copy(d.path + ".1")
			d.rename(d.path, filepath.Join(d.t.TempDir(), "elsewhere"))
		}, 2},
		{"copied and truncated", func(d *logDir) {
			d.write(2)
			d.copy(d.path + ".1")
			d.truncate()
		}, 2},
		{"copied and refilled past the cursor", func(d *logDir) {
			d.write(2)
			d.copy(d.path + ".1")
			d.truncate()
			d.write(40)
		}, 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := &logDir{t: t, path: filepath.Join(t.TempDir(), "access.log")}
			d.write(10)
			srv := newStreamServer(t, streamConfig(d.path), nil)
			cl := openStream(t, srv, q("tail", "0"), "")
			cursor := last(cl.until(isCheckpoint, 5*time.Second)).ID
			cl.close()

			c.move(d)
			d.write(5)
			cursor, gen := d.resumed(srv, cursor, 11)
			if gen != c.gen {
				t.Errorf("generation %d, want %d", gen, c.gen)
			}
			// The cursor after the move works like the one before it.
			from := d.n + 1
			d.write(3)
			if _, gen := d.resumed(srv, cursor, from); gen != c.gen {
				t.Errorf("generation %d after another resume, want %d", gen, c.gen)
			}
		})
	}
}

func (d *logDir) truncate() {
	d.t.Helper()
	if err := os.Truncate(d.path, 0); err != nil {
		d.t.Fatal(err)
	}
}

// TestCursorRefusesAnotherLog: a file that took the log's place, longer than
// the cursor's offset and even under the same inode, is not the log.
func TestCursorRefusesAnotherLog(t *testing.T) {
	d := &logDir{t: t, path: filepath.Join(t.TempDir(), "access.log")}
	d.write(10)
	srv := newStreamServer(t, streamConfig(d.path), nil)
	cl := openStream(t, srv, q("tail", "0"), "")
	cursor := last(cl.until(isCheckpoint, 5*time.Second)).ID
	cl.close()
	d.truncate()
	d.write(30)
	cl = openStream(t, srv, q("tail", "0"), cursor)
	defer cl.close()
	if fs := cl.until(isCheckpoint, 5*time.Second); fs[0].Event != "error" || fs[1].Event != "gap" {
		t.Fatalf("frames %+v, want an expired cursor", fs)
	}
}

// TestCursorVersions: a cursor of an agent without marks still resumes and
// is marked at once, and many files never make a cursor too long.
func TestCursorVersions(t *testing.T) {
	d := &logDir{t: t, path: filepath.Join(t.TempDir(), "access.log")}
	d.write(10)
	srv := newStreamServer(t, streamConfig(d.path), nil)
	signer := srv.h.streamSigner()
	win, err := logs.PlanTail(d.path, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	_ = win.Close()
	old := streamCursor{IssuedAt: time.Now(), Positions: []cursorPos{
		{ID: sourceID(d.path), Source: win.Source, Offset: win.Boundary}}}
	cl := openStream(t, srv, nil, signer.encodeVersion(old, cursorNoMarks))
	cursor := last(cl.until(isCheckpoint, 5*time.Second)).ID
	cl.close()
	if c, err := signer.decode(cursor); err != nil || c.Positions[0].Mark.N == 0 {
		t.Fatalf("cursor %+v, %v; want a mark", c, err)
	}
	d.copy(d.path + ".new")
	d.rename(d.path+".new", d.path)
	d.write(2)
	d.resumed(srv, cursor, 11)

	many := streamCursor{IssuedAt: time.Now()}
	for i := range 32 {
		many.Positions = append(many.Positions, cursorPos{ID: sourceID(reqPath(i)), Offset: 1 << 30,
			Source: logs.RecordSource{Device: 1, Inode: 1 << 24, Generation: 1}, Mark: signer.mark([]byte("a line\n"))})
	}
	text := signer.encode(many)
	if c, err := signer.decode(text); err != nil || len(text) > cursorMaxLen || len(c.Positions) != 32 {
		t.Fatalf("%d characters, %v", len(text), err)
	}
}
