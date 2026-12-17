package logs

import (
	"encoding/json"
	"reflect"
	"regexp"
	"testing"
)

var contractTimestampRE = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z$`)

func FuzzParseTraefikLog(f *testing.F) {
	seeds := []string{
		`{"ClientAddr":"1.1.1.1:1234","RequestMethod":"GET","RequestPath":"/","DownstreamStatus":200}`,
		`{"time":"2025-10-25T21:11:49Z","request_X-Real-IP":"103.4.250.66","RequestPath":"/fallback"}`,
		`192.168.1.100 - - [15/May/2025:12:06:30 +0000] "GET /api HTTP/1.1" 200 1024 "-" "Mozilla/5.0" 42 "router" "http://backend" 150ms`,
		`192.168.1.100 - - [15/May/2025:12:06:30 +0000] "GET /api HTTP/1.1" 200 1024 "-" "Mozilla/5.0"`,
		`{"invalid":`,
		`not a traefik log line`,
		``,
	}

	// Every committed Traefik fixture line seeds the corpus too
	// (testdata/traefik/<tag>/, see fixtures_test.go).
	seeds = append(seeds, fixtureSeedLines(f)...)

	for _, seed := range seeds {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, line string) {
		rec, err := ParseRecord(line)
		if err != nil || rec == nil {
			if rec != nil {
				t.Fatal("record returned with an error")
			}
			return
		}

		// The parser reads nothing but the line: no clock, no state.
		again, _ := ParseRecord(line)
		if !reflect.DeepEqual(rec, again) {
			t.Fatal("parsing the same line twice gave different records")
		}

		switch rec.Kind {
		case KindAccess:
			if rec.Error != nil {
				t.Fatal("access record carries an error-log part")
			}
		case KindError:
			if rec.Error == nil {
				t.Fatal("error record has no error-log part")
			}
		default:
			t.Fatalf("unknown kind %q", rec.Kind)
		}
		if rec.StartUTC.IsZero() != (rec.HasIssue(IssueTimestampMissing) || rec.HasIssue(IssueTimestampInvalid)) {
			t.Fatalf("zero start time and timestamp issue disagree: %v %v", rec.StartUTC, rec.Issues)
		}
		if rec.ClientPort != nil && (*rec.ClientPort < 1 || *rec.ClientPort > 65535) {
			t.Fatalf("client port %d out of range", *rec.ClientPort)
		}
		if rec.Legacy() == nil {
			t.Fatal("no legacy record")
		}

		out, ok := rec.LogRecord()
		if ok != (rec.Kind == KindAccess) {
			t.Fatalf("LogRecord ok=%v for kind %s", ok, rec.Kind)
		}
		if !ok {
			return
		}
		b, err := json.Marshal(out)
		if err != nil {
			t.Fatalf("contract record does not marshal: %v", err)
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		if ts, isString := m["timestamp"].(string); isString && !contractTimestampRE.MatchString(ts) {
			t.Fatalf("timestamp %q does not match the contract", ts)
		}
		for k, v := range m {
			if s, isString := v.(string); isString && s == "" {
				t.Fatalf("contract field %s is an empty string", k)
			}
		}
	})
}
