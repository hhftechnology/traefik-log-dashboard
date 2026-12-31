package logs

import (
	"net/netip"
	"testing"
)

func TestParseUnusualJSONValues(t *testing.T) {
	const head = `{"RequestMethod":"GET","RequestPath":"/","StartUTC":"2026-01-02T03:04:05Z","DownstreamStatus":200`
	for _, tc := range []struct {
		name, line string
		wantErr    bool
	}{
		{"nested object", head + `,"extra":{"a":[1,true,null]}}`, false},
		{"origin and downstream headers", head + `,"origin_Content-Type":"text/html","downstream_X-Test":"1"}`, false},
		{"null values", head + `,"ClientHost":null,"ServiceName":null,"RequestPort":null}`, false},
		{"port out of range", head + `,"ClientPort":"99999"}`, false},
		{"negative values", head + `,"Duration":-5,"DownstreamContentSize":-1}`, false},
		{"escaped text", head + `,"RouterName":"a\u0041\n\"b\""}`, false},
		{"status out of range", `{"RequestMethod":"GET","RequestPath":"/","DownstreamStatus":99999999999}`, false},
		{"local start time only", `{"RequestMethod":"GET","RequestPath":"/","StartLocal":"2026-01-02T05:04:05+02:00"}`, false},
		{"status is a boolean", head + `,"OriginStatus":true}`, true},
		{"status is a fraction", head + `,"OriginStatus":1.5}`, true},
		{"router is an object", head + `,"RouterName":{}}`, true},
		{"router is an array", head + `,"RouterName":[]}`, true},
		{"array", `[1,2]`, true},
		{"cut off", head, true},
		{"trailing text", head + `} trailing`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec, err := ParseRecordWithOptions(tc.line, DefaultParseOptions())
			if tc.wantErr {
				if err == nil {
					t.Fatalf("got %+v and no error", rec)
				}
				return
			}
			if err != nil || rec == nil || rec.Kind != KindAccess {
				t.Fatalf("got %+v, %v", rec, err)
			}
		})
	}
}

func TestParseCLFBrokenLines(t *testing.T) {
	const good = `192.0.2.1 - - [02/Jan/2026:03:04:05 +0000] "GET / HTTP/1.1" 200 10 "-" "agent" 1 "rt@docker" "http://192.0.2.9:80" 7ms`
	if rec, err := ParseRecordWithOptions(good, DefaultParseOptions()); err != nil || rec == nil {
		t.Fatalf("the control line: %v, %v", rec, err)
	}
	for _, line := range []string{
		`192.0.2.1 - - [02/Jan/2026:03:04:05 +0000] "GET / HTTP/1.1" x 10 "-" "agent" 1 "rt" "u" 7ms`,
		`192.0.2.1 - - [02/Jan/2026:03:04:05 +0000] "GET / HTTP/1.1" 200 10 "-" "agent`,
		`192.0.2.1 - - [02/Jan/2026:03:04:05 +0000] "GET / HTTP/1.1" 200`,
		`192.0.2.1 - - [02/Jan/2026:03:04:05 +0000`,
		`192.0.2.1 - -`,
		`192.0.2.1`,
	} {
		if rec, err := ParseRecordWithOptions(line, DefaultParseOptions()); err == nil && rec != nil && rec.Kind == KindAccess && rec.DownstreamStatus != nil && *rec.DownstreamStatus == 200 && line != good {
			t.Errorf("%q was read as a whole access record: %+v", line, rec)
		}
	}
	if rec, err := ParseTraefikLog(""); rec != nil || err != nil {
		t.Errorf("an empty line gave %v, %v", rec, err)
	}
}

func TestClientIPSettings(t *testing.T) {
	headers, unknown := ParseClientIPHeaders(" x-forwarded-for, ,x-real-ip,X-Nope")
	if len(headers) == 0 || headers[0] != HeaderXForwardedFor || len(unknown) != 1 {
		t.Errorf("headers %v, unknown %v", headers, unknown)
	}
	prefixes, bad := ParseTrustedProxies("192.0.2.0/24, ,198.51.100.7,nope")
	if len(prefixes) != 2 || prefixes[1] != netip.MustParsePrefix("198.51.100.7/32") || len(bad) != 1 || bad[0] != "nope" {
		t.Errorf("proxies %v, refused %v", prefixes, bad)
	}
	for in, want := range map[string]string{"[2001:db8::1]": "2001:db8::1", "[2001:db8::1]:443": "2001:db8::1", "192.0.2.1:80": "192.0.2.1", "": "", "unknown": ""} {
		a, ok := parseHostAddr(in)
		if ok != (want != "") || ok && a.String() != want {
			t.Errorf("parseHostAddr(%q) = %v, %v; want %q", in, a, ok, want)
		}
	}
}

func TestBatchParse(t *testing.T) {
	if got := ParseTraefikLogsBatched(testLogLines, 0); len(got) != len(testLogLines) {
		t.Errorf("a batch size of 0 parsed %d of %d lines", len(got), len(testLogLines))
	}
}

// Fields of Traefik's own log keep their value whatever its JSON type.
func TestErrorLogFieldTypes(t *testing.T) {
	rec, err := ParseRecordWithOptions(`{"level":"error","time":"2026-01-02T03:04:05Z","message":"boom","n":5,"none":null,"list":["a"],"text":"x"}`, DefaultParseOptions())
	if err != nil || rec == nil || rec.Kind != KindError {
		t.Fatalf("got %+v, %v", rec, err)
	}
	for k, want := range map[string]string{"n": "5", "none": "", "list": `["a"]`, "text": "x"} {
		if got, ok := rec.Error.Fields[k]; !ok || got != want {
			t.Errorf("field %s = %q (present: %v), want %q", k, got, ok, want)
		}
	}
}

func TestCLFRequestLine(t *testing.T) {
	str := func(s *string) string {
		if s == nil {
			return "-"
		}
		return *s
	}
	for request, want := range map[string]string{
		"-": "- - -", "GET": "GET - -", "GET /x": "GET /x -", "GET /a b HTTP/1.1": "GET /a b HTTP/1.1",
	} {
		rec, err := ParseRecordWithOptions(`192.0.2.1 - - [02/Jan/2026:03:04:05 +0000] "`+request+`" 200 10 "-" "agent" 1 "rt@docker" "http://192.0.2.9:80" 7ms`, DefaultParseOptions())
		if err != nil || rec == nil {
			t.Errorf("%q: %v, %v", request, rec, err)
			continue
		}
		if got := str(rec.RequestMethod) + " " + str(rec.RequestPath) + " " + str(rec.RequestProtocol); got != want {
			t.Errorf("%q was read as %q, want %q", request, got, want)
		}
	}
}

func TestForwardedForOnlyProxies(t *testing.T) {
	proxies := []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}
	if a, ok := selectFromList("192.0.2.1, 192.0.2.2", proxies); !ok || a.String() != "192.0.2.1" {
		t.Errorf("got %v, %v; want the leftmost address", a, ok)
	}
	if _, ok := selectFromList("198.51.100.1, nope, 192.0.2.2", proxies); ok {
		t.Error("walked past an unreadable address")
	}
}

func TestDefaultOptionsFallBack(t *testing.T) {
	before := DefaultParseOptions()
	t.Cleanup(func() { SetDefaultParseOptions(before) })
	SetDefaultParseOptions(ParseOptions{})
	if got := DefaultParseOptions(); len(got.ClientIPHeaders) != len(DefaultClientIPHeaders) || len(got.TrustedProxies) != len(DefaultTrustedProxies) {
		t.Errorf("empty options gave %+v", got)
	}
}
