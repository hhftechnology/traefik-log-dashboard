package validate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

const apiDir = "../.."

// fixtures lists every stream fixture with the result it must give: "" for a
// fixture that passes, or a phrase of the failure for an invalid-* fixture.
// api/fixtures/stream/README.md lists the same cases.
var fixtures = map[string]string{
	"valid-basic":                   "",
	"valid-ipv6":                    "",
	"valid-status-zero":             "",
	"valid-missing-fields":          "",
	"valid-split-frames":            "",
	"valid-rotation-gap":            "",
	"valid-resume-after-checkpoint": "",
	"valid-end-timeout":             "",
	"error-unauthorized":            "",
	"error-agent-forbidden":         "",
	"error-incompatible-peer":       "",
	"error-expired-cursor":          "",
	"error-cross-agent-cursor":      "",
	"invalid-missing-seq":           "missing property 'seq'",
	"invalid-zero-for-missing":      "/record/clientPort",
	"invalid-truncated-json":        "not one JSON value",
	"invalid-extra-field":           "additional properties 'status' not allowed",
	"invalid-seq-out-of-order":      "seq 1 follows seq 2",
}

func loadSuite(t *testing.T) *Suite {
	t.Helper()
	s, err := Load(apiDir)
	if err != nil {
		t.Fatalf("load the event schemas: %v", err)
	}
	return s
}

func fixturePath(name string) string {
	return filepath.Join(apiDir, "fixtures", "stream", name+".sse")
}

func TestStreamFixturesMatchSchemas(t *testing.T) {
	s := loadSuite(t)

	files, err := filepath.Glob(filepath.Join(apiDir, "fixtures", "stream", "*.sse"))
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	for _, f := range files {
		found = append(found, strings.TrimSuffix(filepath.Base(f), ".sse"))
	}
	var listed []string
	for name := range fixtures {
		listed = append(listed, name)
	}
	slices.Sort(found)
	slices.Sort(listed)
	if !slices.Equal(found, listed) {
		t.Fatalf("fixture files %v differ from the cases listed in the test %v", found, listed)
	}

	for name, want := range fixtures {
		t.Run(name, func(t *testing.T) {
			err := s.CheckFile(fixturePath(name))
			switch {
			case strings.HasPrefix(name, "invalid-"):
				if err == nil {
					t.Fatalf("an invalid fixture passed; it must fail with %q", want)
				}
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("failed for another reason: %v\nwant a failure containing %q", err, want)
				}
			case err != nil:
				t.Fatalf("a valid fixture failed: %v", err)
			}
		})
	}
}

// Every stream decodes to the same frames however it is split, and the split
// frames fixture is cut at every byte.
func TestStreamFixturesDecodeInAnyChunks(t *testing.T) {
	for name := range fixtures {
		if name == "invalid-truncated-json" {
			continue
		}
		raw, err := os.ReadFile(fixturePath(name))
		if err != nil {
			t.Fatal(err)
		}
		resp, err := ParseResponse(raw)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if resp.Status != 200 {
			continue
		}
		whole, err := Decode(resp.Body)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(whole) == 0 {
			t.Fatalf("%s: no frames", name)
		}
		bytewise := make([][]byte, len(resp.Body))
		for i := range resp.Body {
			bytewise[i] = resp.Body[i : i+1]
		}
		got, err := DecodeChunks(bytewise...)
		if err != nil || !reflect.DeepEqual(got, whole) {
			t.Fatalf("%s: byte-by-byte decoding gave %v, %v; whole body gave %v", name, got, err, whole)
		}
		if name != "valid-split-frames" {
			continue
		}
		for cut := 1; cut < len(resp.Body); cut++ {
			got, err := DecodeChunks(resp.Body[:cut], resp.Body[cut:])
			if err != nil || !reflect.DeepEqual(got, whole) {
				t.Fatalf("%s: split at byte %d gave %v, %v", name, cut, got, err)
			}
		}
	}
}

func TestDecoderFollowsTheEventStreamRules(t *testing.T) {
	want := []Frame{{Event: "log", ID: "a1", HasID: true, Data: "one\ntwo", DataLines: 2}}
	for _, body := range []string{
		"id: a1\nevent: log\ndata: one\ndata: two\n\n",
		"id: a1\r\nevent: log\r\ndata: one\r\ndata: two\r\n\r\n",
		"id: a1\revent: log\rdata: one\rdata: two\r\r",
		"\uFEFF: comment\nid:a1\nevent:log\ndata:one\ndata:two\n\n",
	} {
		got, err := Decode([]byte(body))
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("Decode(%q) = %v, %v; want %v", body, got, err, want)
		}
	}
	if got, _ := Decode([]byte("event: log\n\n: ping\n\n")); len(got) != 0 {
		t.Errorf("a frame without data was dispatched: %v", got)
	}
	if got, _ := Decode([]byte("data: x\n\n")); len(got) != 1 || got[0].Event != "message" {
		t.Errorf("a frame without an event name is not a message: %v", got)
	}
	if _, err := Decode([]byte("event: log\ndata: x\n")); err == nil {
		t.Error("a stream that ends inside a frame was accepted")
	}
}

// Missing and zero stay distinct: the status-zero fixture carries measured
// zeros, the missing-fields fixture carries nulls, and both pass, while a zero
// written for an unknown port fails (TestStreamFixturesMatchSchemas).
func TestMissingIsNotZero(t *testing.T) {
	first := func(name string) map[string]any {
		t.Helper()
		raw, err := os.ReadFile(fixturePath(name))
		if err != nil {
			t.Fatal(err)
		}
		resp, err := ParseResponse(raw)
		if err != nil {
			t.Fatal(err)
		}
		frames, err := Decode(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		var ev struct {
			Record map[string]any `json:"record"`
		}
		d := json.NewDecoder(strings.NewReader(frames[0].Data))
		d.UseNumber()
		if err := d.Decode(&ev); err != nil {
			t.Fatal(err)
		}
		return ev.Record
	}
	zero := first("valid-status-zero")
	for _, field := range []string{"downstreamStatus", "originStatus", "durationMs", "downstreamContentBytes"} {
		if zero[field] != json.Number("0") {
			t.Errorf("valid-status-zero: %s is %v, want a measured 0", field, zero[field])
		}
	}
	missing := first("valid-missing-fields")
	for _, field := range []string{"originStatus", "originDurationMs", "clientPort", "requestContentBytes"} {
		if v, ok := missing[field]; !ok || v != nil {
			t.Errorf("valid-missing-fields: %s is %v (present %v), want null", field, v, ok)
		}
	}
}

// The event schemas restate the shared definitions of api/openapi.yaml so
// they can be used on their own; this keeps the two copies equal, and checks
// that the stream operation lists every event.
func TestEventSchemasMatchTheContract(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(apiDir, "openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	schemas := dig(doc, "components", "schemas").(map[string]any)
	common := readJSON(t, filepath.Join(apiDir, "events", "common.schema.json"))
	defs := common["$defs"].(map[string]any)
	for _, name := range []string{"RequestId", "ErrorCode", "Cursor", "Timestamp", "DurationMs", "SizeBytes", "AgentId"} {
		if got, want := normalize(defs[name]), normalize(schemas[name]); !reflect.DeepEqual(got, want) {
			t.Errorf("events/common.schema.json $defs.%s = %v\ndiffers from components.schemas.%s = %v", name, got, name, want)
		}
	}
	errEvent := readJSON(t, filepath.Join(apiDir, "events", "error.schema.json"))
	if got, want := normalize(errEvent), normalize(schemas["Error"]); !reflect.DeepEqual(got, want) {
		t.Errorf("events/error.schema.json = %v\ndiffers from components.schemas.Error = %v", got, want)
	}

	op, ok := dig(doc, "paths", "/agents/{agentId}/logs/stream", "get").(map[string]any)
	if !ok {
		t.Fatal("api/openapi.yaml has no GET /agents/{agentId}/logs/stream")
	}
	events, _ := op["x-events"].(map[string]any)
	var names []string
	for name := range events {
		names = append(names, name)
	}
	slices.Sort(names)
	wantNames := slices.Clone(EventNames)
	slices.Sort(wantNames)
	if !slices.Equal(names, wantNames) {
		t.Fatalf("x-events lists %v, want %v", names, wantNames)
	}
	for name, ref := range events {
		component := strings.TrimPrefix(dig(ref, "$ref").(string), "#/components/schemas/")
		file, _ := dig(schemas, component, "$ref").(string)
		if file != "./events/"+name+".schema.json" {
			t.Errorf("x-events.%s points at components.schemas.%s, which refers to %q, not ./events/%s.schema.json", name, component, file, name)
		}
	}
}

func dig(v any, keys ...string) any {
	for _, k := range keys {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[k]
	}
	return v
}

func readJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return m
}

// normalize drops annotations and the document-level keywords, maps local
// references in either file to the bare definition name, and turns numbers
// into float64, so the YAML and JSON copies compare equal.
func normalize(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, val := range x {
			switch k {
			case "description", "examples", "title", "$schema", "$comment", "$defs":
				continue
			case "$ref":
				s := val.(string)
				s = s[strings.LastIndex(s, "/")+1:]
				out[k] = s
			default:
				out[k] = normalize(val)
			}
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i := range x {
			out[i] = normalize(x[i])
		}
		return out
	case int:
		return float64(x)
	case int64:
		return float64(x)
	default:
		return x
	}
}
