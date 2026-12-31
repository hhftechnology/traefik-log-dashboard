package validate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dlclark/regexp2"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// EventNames lists the stream events, in the order api/openapi.yaml lists them.
var EventNames = []string{"log", "checkpoint", "gap", "end", "error"}

// errorCodes lists, for each HTTP status, the error codes it may carry
// (api/README.md, Errors).
var errorCodes = map[int][]string{
	400: {"bad_request", "validation_failed", "cursor_invalid"},
	401: {"unauthorized"},
	403: {"forbidden"},
	404: {"not_found"},
	409: {"conflict", "cursor_expired"},
	422: {"validation_failed"},
	429: {"rate_limited"},
	500: {"internal"},
	502: {"agent_unreachable", "agent_incompatible"},
	503: {"unavailable"},
	504: {"gateway_timeout"},
}

// Suite holds the compiled event schemas.
type Suite struct {
	events    map[string]*jsonschema.Schema
	errorBody *jsonschema.Schema
	requestID *jsonschema.Schema
	cursor    *jsonschema.Schema
}

// Load compiles the event schemas in apiDir/events.
func Load(apiDir string) (*Suite, error) {
	dir, err := filepath.Abs(filepath.Join(apiDir, "events"))
	if err != nil {
		return nil, err
	}
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	c.AssertFormat()
	// JSON Schema patterns are ECMA-262 regular expressions. Go's regexp
	// rejects some of them, such as the Cursor pattern's {1,1024} repeat.
	c.UseRegexpEngine(ecmaRegexp)
	s := &Suite{events: map[string]*jsonschema.Schema{}}
	for _, name := range EventNames {
		sch, err := c.Compile(filepath.Join(dir, name+".schema.json"))
		if err != nil {
			return nil, fmt.Errorf("compile the %s event schema: %w", name, err)
		}
		s.events[name] = sch
	}
	s.errorBody = s.events["error"]
	common := filepath.Join(dir, "common.schema.json")
	if s.requestID, err = c.Compile(common + "#/$defs/RequestId"); err != nil {
		return nil, fmt.Errorf("compile RequestId: %w", err)
	}
	if s.cursor, err = c.Compile(common + "#/$defs/Cursor"); err != nil {
		return nil, fmt.Errorf("compile Cursor: %w", err)
	}
	return s, nil
}

// CheckFile checks one fixture file.
func (s *Suite) CheckFile(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return s.Check(raw)
}

// Check checks one fixture: the response head, then either the JSON error
// body or every frame of the event stream.
func (s *Suite) Check(raw []byte) error {
	resp, err := ParseResponse(raw)
	if err != nil {
		return err
	}
	requestID := resp.Header.Get("X-Request-Id")
	if err := s.requestID.Validate(requestID); err != nil {
		return fmt.Errorf("X-Request-Id %q is missing or malformed", requestID)
	}
	mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if resp.Status != 200 {
		return s.checkErrorResponse(resp, mediaType, requestID)
	}
	if mediaType != "text/event-stream" {
		return fmt.Errorf("a 200 answer has Content-Type %q, not text/event-stream", mediaType)
	}
	for name, want := range map[string]string{"Cache-Control": "no-store", "X-Accel-Buffering": "no"} {
		if got := resp.Header.Get(name); got != want {
			return fmt.Errorf("header %s is %q, not %q", name, got, want)
		}
	}
	frames, err := Decode(resp.Body)
	if err != nil {
		return err
	}
	st := stream{suite: s, requestID: requestID}
	for i, f := range frames {
		if err := st.check(f); err != nil {
			return fmt.Errorf("frame %d (%s): %w", i+1, f.Event, err)
		}
	}
	return nil
}

func (s *Suite) checkErrorResponse(resp *Response, mediaType, requestID string) error {
	if mediaType != "application/json" {
		return fmt.Errorf("a %d answer has Content-Type %q, not application/json", resp.Status, mediaType)
	}
	body, err := parseJSON([]byte(strings.TrimSpace(string(resp.Body))))
	if err != nil {
		return err
	}
	if err := s.errorBody.Validate(body); err != nil {
		return fmt.Errorf("the error body does not match the error schema: %w", err)
	}
	obj, _ := body.(map[string]any)
	code, _ := obj["error"].(string)
	if !slices.Contains(errorCodes[resp.Status], code) {
		return fmt.Errorf("status %d does not carry error code %q (allowed: %v)", resp.Status, code, errorCodes[resp.Status])
	}
	if obj["requestId"] != requestID {
		return fmt.Errorf("requestId %v differs from the X-Request-Id header %q", obj["requestId"], requestID)
	}
	return nil
}

// stream tracks the rules that span frames.
type stream struct {
	suite     *Suite
	requestID string
	lastSeq   int64
	agentID   string
	ended     bool
	offsets   map[string]int64
}

func (st *stream) check(f Frame) error {
	if st.ended {
		return errors.New("a frame follows the end event")
	}
	sch, ok := st.suite.events[f.Event]
	if !ok {
		return fmt.Errorf("unknown event name %q", f.Event)
	}
	if f.DataLines != 1 {
		return fmt.Errorf("the server sends one data line per event, this frame has %d", f.DataLines)
	}
	v, err := parseJSON([]byte(f.Data))
	if err != nil {
		return err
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
		if err := st.sameAgent(obj); err != nil {
			return err
		}
	default:
		if f.HasID {
			return errors.New("only log and checkpoint frames move the resume position, so this frame must not carry an id")
		}
	}
	switch f.Event {
	case "log":
		seq := number(obj["seq"])
		if seq != st.lastSeq+1 {
			return fmt.Errorf("seq %d follows seq %d; seq goes up by one per log event", seq, st.lastSeq)
		}
		st.lastSeq = seq
		src := obj["source"].(map[string]any)
		key := fmt.Sprintf("%v/%v", src["id"], number(src["generation"]))
		off := number(obj["offset"])
		if st.offsets == nil {
			st.offsets = map[string]int64{}
		}
		if last, ok := st.offsets[key]; ok && off <= last {
			return fmt.Errorf("offset %d does not move past offset %d in %s", off, last, key)
		}
		st.offsets[key] = off
	case "checkpoint":
		if obj["cursor"] != f.ID {
			return fmt.Errorf("cursor %v differs from the frame id %q", obj["cursor"], f.ID)
		}
		if seq := number(obj["seq"]); seq != st.lastSeq {
			return fmt.Errorf("seq %d is not the last log seq %d", seq, st.lastSeq)
		}
	case "gap":
		if after := number(obj["afterSeq"]); after != st.lastSeq {
			return fmt.Errorf("afterSeq %d is not the last log seq %d", after, st.lastSeq)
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

func (st *stream) sameAgent(obj map[string]any) error {
	agent, _ := obj["agentId"].(string)
	if st.agentID == "" {
		st.agentID = agent
	} else if agent != st.agentID {
		return fmt.Errorf("agentId %q differs from %q earlier in the stream", agent, st.agentID)
	}
	return nil
}

// parseJSON decodes one JSON value, keeping numbers exact.
func parseJSON(data []byte) (any, error) {
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("the data is not one JSON value: %w", err)
	}
	return v, nil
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

// ecmaRegexp compiles a schema pattern with ECMAScript rules.
func ecmaRegexp(pattern string) (jsonschema.Regexp, error) {
	re, err := regexp2.Compile(pattern, regexp2.ECMAScript)
	if err != nil {
		return nil, err
	}
	re.MatchTimeout = time.Second
	return ecmaPattern{re}, nil
}

type ecmaPattern struct{ re *regexp2.Regexp }

func (p ecmaPattern) MatchString(s string) bool {
	ok, err := p.re.MatchString(s)
	return err == nil && ok
}

func (p ecmaPattern) String() string { return p.re.String() }
