package gen

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// fixturesDir is api/fixtures, relative to this package.
const fixturesDir = "../../../../api/fixtures"

// nonJSONBodies are the fixture answers whose media type is not JSON (an
// NDJSON or CSV export, or the event stream). Their generated responses take
// a reader, so there is no typed body to decode; the stream events are
// checked by api/tools/validate.
var nonJSONBodies = map[string]bool{
	"exportAccessLogs 200": true,
	"exportArchive 200":    true,
	"streamAgentLogs 200":  true,
}

type fixture struct {
	Response struct {
		Status int              `json:"status"`
		Body   *json.RawMessage `json:"body"`
	} `json:"response"`
}

// TestFixturesRoundTrip decodes the answer of every fixture into the
// generated response type of its operation and status, writes it back with
// the generated Visit method the server uses, and expects the same status
// and the same JSON: nothing dropped, nothing added, null kept as null and 0
// kept as 0.
func TestFixturesRoundTrip(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(fixturesDir, "*", "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatalf("no fixtures found under %s", fixturesDir)
	}
	sort.Strings(files)
	for _, file := range files {
		operation := filepath.Base(filepath.Dir(file))
		name := operation + "/" + strings.TrimSuffix(filepath.Base(file), ".json")
		t.Run(name, func(t *testing.T) {
			raw, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			var f fixture
			if err := json.Unmarshal(raw, &f); err != nil {
				t.Fatalf("read fixture: %v", err)
			}
			statuses, ok := responseTypes[operation]
			if !ok {
				t.Fatalf("no generated operation %q", operation)
			}
			key := operation + " " + itoa(f.Response.Status)
			newResponse, ok := statuses[f.Response.Status]
			if !ok {
				t.Fatalf("%s: the contract defines no %d answer", operation, f.Response.Status)
			}
			if nonJSONBodies[key] {
				if newResponse.json {
					t.Fatalf("%s is listed as non-JSON but has a JSON response type", key)
				}
				t.Skipf("%s is not JSON; its records are checked by other tests", key)
			}
			roundTrip(t, newResponse, f)
		})
	}
}

func roundTrip(t *testing.T, rt responseType, f fixture) {
	t.Helper()
	value := reflect.ValueOf(rt.new()).Elem()
	if f.Response.Body != nil {
		if !rt.json {
			t.Fatalf("the fixture has a body but the %d answer has no JSON body", f.Response.Status)
		}
		body := value.FieldByName("Body")
		if !body.IsValid() {
			t.Fatalf("%s has no Body field", value.Type())
		}
		dec := json.NewDecoder(bytes.NewReader(*f.Response.Body))
		dec.DisallowUnknownFields()
		if err := dec.Decode(body.Addr().Interface()); err != nil {
			t.Fatalf("decode into %s: %v", body.Type(), err)
		}
	}
	rec := httptest.NewRecorder()
	visit := visitMethod(t, value)
	out := visit.Call([]reflect.Value{reflect.ValueOf(rec)})
	if err, _ := out[0].Interface().(error); err != nil {
		t.Fatalf("write the answer: %v", err)
	}
	if rec.Code != f.Response.Status {
		t.Errorf("status %d, want %d", rec.Code, f.Response.Status)
	}
	if f.Response.Body == nil {
		if rec.Body.Len() != 0 {
			t.Errorf("body %q, want none", rec.Body.String())
		}
		return
	}
	if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, "application/json") {
		t.Errorf("Content-Type %q, want application/json", got)
	}
	assertSameJSON(t, *f.Response.Body, rec.Body.Bytes())
}

// visitMethod finds the generated Visit<Operation>Response method.
func visitMethod(t *testing.T, value reflect.Value) reflect.Value {
	t.Helper()
	for i := 0; i < value.NumMethod(); i++ {
		m := value.Type().Method(i)
		if strings.HasPrefix(m.Name, "Visit") && strings.HasSuffix(m.Name, "Response") {
			return value.Method(i)
		}
	}
	t.Fatalf("%s has no Visit method", value.Type())
	return reflect.Value{}
}

// assertSameJSON compares two documents value by value. Numbers are kept as
// json.Number, so 0 and 0.0 differ only if their text differs, and null is
// distinct from every other value.
func assertSameJSON(t *testing.T, want, got []byte) {
	t.Helper()
	w, err := decodeAny(want)
	if err != nil {
		t.Fatalf("fixture body: %v", err)
	}
	g, err := decodeAny(got)
	if err != nil {
		t.Fatalf("written body %q: %v", got, err)
	}
	if !reflect.DeepEqual(w, g) {
		t.Errorf("round trip changed the body\nwant %s\ngot  %s", compact(want), compact(got))
	}
}

func decodeAny(b []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	err := dec.Decode(&v)
	return v, err
}

func compact(b []byte) string {
	var buf bytes.Buffer
	if err := json.Compact(&buf, b); err != nil {
		return string(b)
	}
	return buf.String()
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// TestMissingVersusZero checks that the generated types keep a value the
// server does not know (null) apart from a measured zero, in both
// directions.
func TestMissingVersusZero(t *testing.T) {
	cases := []struct {
		name string
		body string
		into any
	}{
		{"agent health latency unknown", `{"agentId":"agt_01","status":"unknown","checkedAt":null,"latencyMs":null,"version":null,"error":null,"message":null}`, new(AgentHealth)},
		{"agent health latency zero", `{"agentId":"agt_01","status":"online","checkedAt":"2026-01-02T03:04:05.000Z","latencyMs":0,"version":"4.0.0","error":null,"message":null}`, new(AgentHealth)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dec := json.NewDecoder(strings.NewReader(c.body))
			dec.DisallowUnknownFields()
			if err := dec.Decode(c.into); err != nil {
				t.Fatalf("decode: %v", err)
			}
			out, err := json.Marshal(c.into)
			if err != nil {
				t.Fatalf("encode: %v", err)
			}
			assertSameJSON(t, []byte(c.body), out)
		})
	}

	var unknown, zero AgentHealth
	if err := json.Unmarshal([]byte(cases[0].body), &unknown); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(cases[1].body), &zero); err != nil {
		t.Fatal(err)
	}
	if !unknown.LatencyMs.IsNull() {
		t.Error("latencyMs null did not decode as null")
	}
	if zero.LatencyMs.IsNull() {
		t.Error("latencyMs 0 decoded as null")
	}
	if v, err := zero.LatencyMs.Get(); err != nil || v != 0 {
		t.Errorf("latencyMs 0 decoded as %v, %v", v, err)
	}
}
