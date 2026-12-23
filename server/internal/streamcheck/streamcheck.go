// Package streamcheck checks log stream output against the contract in
// api/events/ and makes synthetic Traefik access log lines. Only tests import
// it, so it never reaches the release binary.
//
// The rules that span frames are the ones api/tools/validate applies to the
// stream fixtures: every event matches its schema, log and checkpoint frames
// carry a cursor id and no other frame does, seq goes up by one per log
// event, a checkpoint repeats the last seq and its own id, offsets move
// forward within one source generation, an error event names the request,
// and nothing follows end.
package streamcheck

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// EventNames are the stream events of the contract.
var EventNames = []string{"log", "checkpoint", "gap", "end", "error"}

// Suite holds the compiled event schemas.
type Suite struct {
	events map[string]*jsonschema.Schema
	cursor *jsonschema.Schema
}

// APIDir is the repository's api/ directory, found from this file.
func APIDir() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", "..", "api")
}

// Load compiles the schemas in api/events.
func Load() (*Suite, error) {
	dir, err := filepath.Abs(filepath.Join(APIDir(), "events"))
	if err != nil {
		return nil, err
	}
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	c.AssertFormat()
	c.UseRegexpEngine(compileRegexp)
	s := &Suite{events: map[string]*jsonschema.Schema{}}
	for _, name := range EventNames {
		sch, err := c.Compile(filepath.Join(dir, name+".schema.json"))
		if err != nil {
			return nil, fmt.Errorf("compile the %s event schema: %w", name, err)
		}
		s.events[name] = sch
	}
	if s.cursor, err = c.Compile(filepath.Join(dir, "common.schema.json") + "#/$defs/Cursor"); err != nil {
		return nil, fmt.Errorf("compile Cursor: %w", err)
	}
	return s, nil
}

// ValidateError checks a JSON Error body, which has the error event's shape.
func (s *Suite) ValidateError(body []byte) error {
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("the body is not one JSON value: %w", err)
	}
	return s.events["error"].Validate(v)
}

// Frame is one event as a client received it.
type Frame struct {
	Event string
	Data  string
	ID    string
	HasID bool
}

// Stream checks the frames of one connection in order.
type Stream struct {
	suite     *Suite
	requestID string
	lastSeq   int64
	agentID   string
	ended     bool
	offsets   map[string]int64
}

// NewStream starts checking a connection whose X-Request-Id is requestID.
func (s *Suite) NewStream(requestID string) *Stream {
	return &Stream{suite: s, requestID: requestID, offsets: map[string]int64{}}
}

// LastSeq is the seq of the last log event checked.
func (st *Stream) LastSeq() int64 { return st.lastSeq }

// Check checks the next frame.
func (st *Stream) Check(f Frame) error {
	if st.ended {
		return errors.New("a frame follows the end event")
	}
	sch, ok := st.suite.events[f.Event]
	if !ok {
		return fmt.Errorf("unknown event name %q", f.Event)
	}
	if strings.Contains(f.Data, "\n") {
		return errors.New("the server sends one data line per event")
	}
	v, err := jsonschema.UnmarshalJSON(strings.NewReader(f.Data))
	if err != nil {
		return fmt.Errorf("the data is not one JSON value: %w", err)
	}
	if err := sch.Validate(v); err != nil {
		return err
	}
	obj := v.(map[string]any)
	switch f.Event {
	case "log", "checkpoint":
		if !f.HasID {
			return errors.New("the frame has no id field (the resume position)")
		}
		if err := st.suite.cursor.Validate(f.ID); err != nil {
			return fmt.Errorf("id %q is not a cursor", f.ID)
		}
		agent, _ := obj["agentId"].(string)
		if st.agentID == "" {
			st.agentID = agent
		} else if agent != st.agentID {
			return fmt.Errorf("agentId %q differs from %q earlier in the stream", agent, st.agentID)
		}
	default:
		if f.HasID {
			return errors.New("only log and checkpoint frames carry an id")
		}
	}
	switch f.Event {
	case "log":
		seq := number(obj["seq"])
		if seq != st.lastSeq+1 {
			return fmt.Errorf("seq %d follows seq %d", seq, st.lastSeq)
		}
		st.lastSeq = seq
		src := obj["source"].(map[string]any)
		key := fmt.Sprintf("%v/%v", src["id"], number(src["generation"]))
		off := number(obj["offset"])
		if last, ok := st.offsets[key]; ok && off <= last {
			return fmt.Errorf("offset %d does not move past offset %d in %s", off, last, key)
		}
		st.offsets[key] = off
	case "checkpoint":
		if obj["cursor"] != f.ID {
			return fmt.Errorf("cursor %v differs from the frame id %q", obj["cursor"], f.ID)
		}
		if seq := number(obj["seq"]); seq != st.lastSeq {
			return fmt.Errorf("checkpoint seq %d is not the last log seq %d", seq, st.lastSeq)
		}
	case "end":
		st.ended = true
	case "error":
		if obj["requestId"] != st.requestID {
			return fmt.Errorf("requestId %v differs from the X-Request-Id header %q", obj["requestId"], st.requestID)
		}
	}
	return nil
}

func number(v any) int64 {
	n, ok := v.(json.Number)
	if !ok {
		return -1
	}
	i, err := n.Int64()
	if err != nil {
		return -1
	}
	return i
}

// cursorPattern is the contract's Cursor pattern. Go's regexp caps a
// repeat at 1000, so it is matched as one or more characters with the
// length checked apart.
const cursorPattern = "^[A-Za-z0-9_-]{1,1024}$"

type lengthLimited struct {
	re  *regexp.Regexp
	max int
	src string
}

func (l lengthLimited) MatchString(s string) bool { return len(s) <= l.max && l.re.MatchString(s) }
func (l lengthLimited) String() string            { return l.src }

func compileRegexp(pattern string) (jsonschema.Regexp, error) {
	if pattern == cursorPattern {
		return lengthLimited{re: regexp.MustCompile("^[A-Za-z0-9_-]+$"), max: 1024, src: pattern}, nil
	}
	return regexp.Compile(pattern)
}
