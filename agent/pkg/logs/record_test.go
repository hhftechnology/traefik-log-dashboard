package logs

import (
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fixtureLine returns line n (from 1) of a synthetic v3.8.2 fixture.
func fixtureLine(t *testing.T, name string, n int) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(fixtureDir(), "synthetic", name))
	if err != nil {
		t.Fatal(err)
	}
	lines := splitFixtureLines(content)
	if n < 1 || n > len(lines) {
		t.Fatalf("%s has no line %d", name, n)
	}
	return lines[n-1]
}

func mustRecord(t *testing.T, line string) *Record {
	t.Helper()
	rec, err := ParseRecord(line)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if rec == nil {
		t.Fatal("line was not recognised")
	}
	return rec
}

func mustContract(t *testing.T, rec *Record) LogRecordJSON {
	t.Helper()
	out, ok := rec.LogRecord()
	if !ok {
		t.Fatal("no contract record for an access line")
	}
	return out
}

func wantInt[T int | int64](t *testing.T, name string, got *T, want T) {
	t.Helper()
	if got == nil || *got != want {
		t.Errorf("%s = %v, want %v", name, deref(got), want)
	}
}

func wantNil[T any](t *testing.T, name string, got *T) {
	t.Helper()
	if got != nil {
		t.Errorf("%s = %v, want null", name, *got)
	}
}

func wantText(t *testing.T, name string, got *string, want string) {
	t.Helper()
	if got == nil || *got != want {
		t.Errorf("%s = %q, want %q", name, deref(got), want)
	}
}

func TestParseStatusZeroKept(t *testing.T) {
	// JSON: downstream 0 (client gave up) stays 0, origin keeps its own 200.
	rec := mustRecord(t, fixtureLine(t, "status-zero.log", 1))
	wantInt(t, "downstreamStatus", rec.DownstreamStatus, 0)
	wantInt(t, "originStatus", rec.OriginStatus, 200)
	if !rec.StatusValid {
		t.Error("status 0 flagged invalid")
	}
	// Common format: status 0 parses instead of being skipped.
	rec = mustRecord(t, fixtureLine(t, "status-zero.log", 3))
	if rec.Format != FormatCommon {
		t.Errorf("format %s, want common", rec.Format)
	}
	wantInt(t, "downstreamStatus", rec.DownstreamStatus, 0)
	wantNil(t, "originStatus", rec.OriginStatus)
	out := mustContract(t, rec)
	wantInt(t, "contract downstreamStatus", out.DownstreamStatus, 0)
}

func TestParseDashMethodProtocol(t *testing.T) {
	rec := mustRecord(t, fixtureLine(t, "dash-fields.log", 1))
	wantNil(t, "requestMethod", rec.RequestMethod)
	wantNil(t, "requestPath", rec.RequestPath)
	wantNil(t, "requestProtocol", rec.RequestProtocol)
	wantNil(t, "downstreamContentSize", rec.DownstreamContentSize)
	wantNil(t, "routerName", rec.RouterName)
	wantInt(t, "downstreamStatus", rec.DownstreamStatus, 400)

	rec = mustRecord(t, fixtureLine(t, "dash-fields.log", 2))
	wantText(t, "requestMethod", rec.RequestMethod, "GET")
	wantText(t, "requestPath", rec.RequestPath, "/seq/dash-fields-2")
	wantNil(t, "requestProtocol", rec.RequestProtocol)

	rec = mustRecord(t, fixtureLine(t, "dash-fields.log", 3))
	wantNil(t, "requestMethod", rec.RequestMethod)
	wantText(t, "requestPath", rec.RequestPath, "/seq/dash-fields-3")
	wantText(t, "requestProtocol", rec.RequestProtocol, "HTTP/1.1")
}

func TestParseEscapedQuotes(t *testing.T) {
	rec := mustRecord(t, fixtureLine(t, "escaped-quote.log", 1))
	if got := rec.Headers.Request["User-Agent"]; got != `quote"inside` {
		t.Errorf("user agent %q", got)
	}
	wantText(t, "routerName", rec.RouterName, "seq@file")
	rec = mustRecord(t, fixtureLine(t, "escaped-quote.log", 2))
	if got := rec.Headers.Request["Referer"]; got != `https://example.test/?q="x"` {
		t.Errorf("referer %q", got)
	}
	if got := rec.Headers.Request["User-Agent"]; got != "fixture/2" {
		t.Errorf("user agent %q", got)
	}
	// A backslash before anything but a quote is kept as it is.
	rec = mustRecord(t, `192.0.2.10 - - [14/Dec/2026:10:00:01 +0000] "GET / HTTP/1.1" 200 1 "-" "a\b\\c\"" 1 "r@file" "-" 1ms`)
	if got := rec.Headers.Request["User-Agent"]; got != `a\b\\c"` {
		t.Errorf("user agent %q", got)
	}
}

func TestParseBadTimestampIsError(t *testing.T) {
	ResetParserMetrics()
	for _, n := range []int{1, 2} {
		rec := mustRecord(t, fixtureLine(t, "bad-timestamp.log", n))
		if !rec.StartUTC.IsZero() {
			t.Errorf("line %d: start %v, want none", n, rec.StartUTC)
		}
		if !rec.HasIssue(IssueTimestampInvalid) {
			t.Errorf("line %d: issues %v", n, rec.Issues)
		}
		if out := mustContract(t, rec); out.Timestamp != nil {
			t.Errorf("line %d: contract timestamp %q, want null", n, *out.Timestamp)
		}
	}
	if got := GetParserMetrics().TimestampErrors; got != 2 {
		t.Errorf("timestamp_errors = %d, want 2", got)
	}
	// A missing timestamp is not an error, and "[-]" reads as missing.
	rec := mustRecord(t, `192.0.2.10 - - [-] "GET / HTTP/1.1" 200 1 "-" "-"`)
	if !rec.HasIssue(IssueTimestampMissing) || rec.HasIssue(IssueTimestampInvalid) {
		t.Errorf("issues %v", rec.Issues)
	}
	if got := GetParserMetrics().TimestampErrors; got != 2 {
		t.Errorf("timestamp_errors = %d after a missing timestamp, want 2", got)
	}
}

func TestParseOutOfRangeStatusFlagged(t *testing.T) {
	ResetParserMetrics()
	rec := mustRecord(t, fixtureLine(t, "out-of-range-status.log", 1))
	wantInt(t, "downstreamStatus", rec.DownstreamStatus, 799)
	wantInt(t, "originStatus", rec.OriginStatus, 42)
	if rec.StatusValid || !rec.HasIssue(IssueStatusInvalid) {
		t.Errorf("status not flagged: valid=%v issues=%v", rec.StatusValid, rec.Issues)
	}
	out := mustContract(t, rec)
	wantInt(t, "contract downstreamStatus", out.DownstreamStatus, 799)

	rec = mustRecord(t, fixtureLine(t, "out-of-range-status.log", 2))
	wantInt(t, "downstreamStatus", rec.DownstreamStatus, 600)
	if rec.StatusValid {
		t.Error("600 not flagged")
	}
	if got := GetParserMetrics().StatusInvalid; got != 2 {
		t.Errorf("status_invalid = %d, want 2", got)
	}
	// Above 999 the contract has no room: the record keeps it, the contract says null.
	rec = mustRecord(t, `{"StartUTC":"2026-12-14T10:00:00Z","DownstreamStatus":1234,"RequestPath":"/"}`)
	wantInt(t, "downstreamStatus", rec.DownstreamStatus, 1234)
	wantNil(t, "contract downstreamStatus", mustContract(t, rec).DownstreamStatus)
}

func TestParseMissingOriginIsNull(t *testing.T) {
	rec := mustRecord(t, fixtureLine(t, "missing-origin.log", 1))
	wantNil(t, "originStatus", rec.OriginStatus)
	wantNil(t, "originContentSize", rec.OriginContentSize)
	wantNil(t, "originDuration", rec.OriginDurationNs)
	wantInt(t, "downstreamStatus", rec.DownstreamStatus, 404)
	out := mustContract(t, rec)
	wantNil(t, "contract originStatus", out.OriginStatus)
	wantNil(t, "contract originContentBytes", out.OriginContentBytes)

	// Common format has no origin fields at all.
	rec = mustRecord(t, fixtureLine(t, "ipv6-clf.log", 1))
	wantNil(t, "common originStatus", rec.OriginStatus)
	wantNil(t, "common originContentSize", rec.OriginContentSize)
}

func TestParseErrorLogMessageKey(t *testing.T) {
	ResetParserMetrics()
	rec := mustRecord(t, fixtureLine(t, "error-log-json.log", 2))
	if rec.Kind != KindError || rec.Format != FormatErrorJSON {
		t.Fatalf("kind %s format %s", rec.Kind, rec.Format)
	}
	if rec.Error.Message != "Error while building router" || rec.Error.Level != "error" {
		t.Errorf("error part %+v", rec.Error)
	}
	if rec.Error.Fields["routerName"] != "broken@file" || rec.Error.Fields["error"] == "" {
		t.Errorf("fields %v", rec.Error.Fields)
	}
	if rec.RequestMethod != nil || rec.RequestPath != nil {
		t.Error("error line has request fields")
	}
	if _, ok := rec.LogRecord(); ok {
		t.Error("error line became a contract access record")
	}
	legacy := rec.Legacy()
	if legacy.Kind != string(KindError) || legacy.Msg != "Error while building router" || legacy.Level != "error" {
		t.Errorf("legacy %+v", legacy)
	}
	if want := "2026-12-14T10:00:01Z"; legacy.Time != want {
		t.Errorf("legacy time %q, want %q", legacy.Time, want)
	}
	rec = mustRecord(t, fixtureLine(t, "error-log-json.log", 1))
	if rec.Kind != KindError || rec.Error.Level != "info" {
		t.Errorf("info line: %s %+v", rec.Kind, rec.Error)
	}
	if got := GetParserMetrics().ErrorLog; got != 2 {
		t.Errorf("error_log = %d, want 2", got)
	}
}

func TestParseErrorLogConsole(t *testing.T) {
	rec := mustRecord(t, fixtureLine(t, "error-log-console.log", 1))
	if rec.Kind != KindError || rec.Format != FormatErrorConsole {
		t.Fatalf("kind %s format %s", rec.Kind, rec.Format)
	}
	if rec.Error.Level != "info" || rec.Error.Message != "Starting provider *file.Provider" || len(rec.Error.Fields) != 0 {
		t.Errorf("line 1: %+v", rec.Error)
	}
	rec = mustRecord(t, fixtureLine(t, "error-log-console.log", 2))
	if rec.Error.Level != "error" || rec.Error.Message != "Error while building router" {
		t.Errorf("line 2: %+v", rec.Error)
	}
	want := map[string]string{"error": `the service "missing@file" does not exist`, "entryPointName": "web", "routerName": "broken@file"}
	for k, v := range want {
		if rec.Error.Fields[k] != v {
			t.Errorf("field %s = %q, want %q", k, rec.Error.Fields[k], v)
		}
	}
	if !rec.StartUTC.Equal(time.Date(2026, 12, 14, 10, 0, 1, 0, time.UTC)) {
		t.Errorf("time %v", rec.StartUTC)
	}
}

func TestParseXFFList(t *testing.T) {
	for _, n := range []int{1, 2} {
		rec := mustRecord(t, fixtureLine(t, "xff-list.log", n))
		if got := rec.ClientIP.String(); got != "198.51.100.2" {
			t.Errorf("line %d: client %s, want the rightmost untrusted hop", n, got)
		}
		// The contract's clientHost is the host as Traefik logged it.
		wantText(t, "contract clientHost", mustContract(t, rec).ClientHost, "203.0.113.9, 198.51.100.2")
		if got := rec.Legacy().ClientHost; got != "198.51.100.2" {
			t.Errorf("line %d: legacy ClientHost %q", n, got)
		}
	}
	// Trusted hops on the right are skipped; an unreadable hop stops the walk.
	line := `{"StartUTC":"2026-12-14T10:00:00Z","ClientHost":"192.0.2.10","request_X-Forwarded-For":"203.0.113.9, 10.0.0.5, 127.0.0.1","RequestPath":"/"}`
	if got := mustRecord(t, line).ClientIP.String(); got != "203.0.113.9" {
		t.Errorf("trusted hops: got %s", got)
	}
	line = `{"StartUTC":"2026-12-14T10:00:00Z","ClientHost":"192.0.2.10","request_X-Forwarded-For":"203.0.113.9, not-an-ip, 10.0.0.5","RequestPath":"/"}`
	rec := mustRecord(t, line)
	if rec.ClientIP.IsValid() || !rec.HasIssue(IssueClientIPInvalid) {
		t.Errorf("bad hop: client %v issues %v", rec.ClientIP, rec.Issues)
	}
}

func TestParseIPv6Full(t *testing.T) {
	rec := mustRecord(t, fixtureLine(t, "ipv6-json.log", 1))
	if got := rec.ClientIP.String(); got != "2001:db8:8c53:9c00:bd88:4066:d542:83bd" {
		t.Errorf("json client %s", got)
	}
	wantInt(t, "clientPort", rec.ClientPort, 2270)
	rec = mustRecord(t, fixtureLine(t, "ipv6-clf.log", 3))
	if got := rec.ClientIP.String(); got != "2001:db8:8c53:9c00:bd88:4066:d542:83bd" {
		t.Errorf("common client %s", got)
	}
	rec = mustRecord(t, fixtureLine(t, "ipv6-clf.log", 2))
	if got := rec.ClientIP.String(); got != "2001:db8::1" {
		t.Errorf("bracketed client %s", got)
	}
	wantInt(t, "bracketed clientPort", rec.ClientPort, 51234)
	for _, n := range []int{1, 2} {
		rec = mustRecord(t, fixtureLine(t, "ipv4-mapped.log", n))
		if got := rec.ClientIP; got != netip.MustParseAddr("192.0.2.1") {
			t.Errorf("ipv4-mapped line %d: %s", n, got)
		}
	}
}

func TestClientIPHeaderPreference(t *testing.T) {
	cf := fixtureLine(t, "custom-client-ip-headers.log", 1)
	real := fixtureLine(t, "custom-client-ip-headers.log", 2)
	noHost := fixtureLine(t, "custom-client-ip-headers.log", 3)

	// Default: X-Forwarded-For only, so these fall back to ClientHost.
	if got := mustRecord(t, cf).ClientIP.String(); got != "192.0.2.10" {
		t.Errorf("default, CF line: %s", got)
	}
	if rec := mustRecord(t, noHost); rec.ClientIP.IsValid() {
		t.Errorf("default, no host: %s", rec.ClientIP)
	}

	opts := ParseOptions{ClientIPHeaders: []string{HeaderCFConnectingIP, HeaderXRealIP, HeaderXForwardedFor}}
	for _, c := range []struct {
		line, want, source string
	}{
		{cf, "198.51.100.7", "header:CF-Connecting-IP"},
		{real, "198.51.100.8", "header:X-Real-IP"},
		{noHost, "198.51.100.9", "header:X-Real-IP"},
	} {
		rec, err := ParseRecordWithOptions(c.line, opts)
		if err != nil {
			t.Fatal(err)
		}
		if rec.ClientIP.String() != c.want || rec.ClientIPSource != c.source {
			t.Errorf("got %s from %s, want %s from %s", rec.ClientIP, rec.ClientIPSource, c.want, c.source)
		}
	}

	headers, unknown := ParseClientIPHeaders(" cf-connecting-ip , X-Real-IP,Forwarded ")
	if len(headers) != 2 || headers[0] != HeaderCFConnectingIP || headers[1] != HeaderXRealIP || len(unknown) != 1 {
		t.Errorf("ParseClientIPHeaders: %v %v", headers, unknown)
	}
	prefixes, bad := ParseTrustedProxies("10.0.0.0/8, 192.0.2.7, nope")
	if len(prefixes) != 2 || len(bad) != 1 || !prefixes[1].Contains(netip.MustParseAddr("192.0.2.7")) {
		t.Errorf("ParseTrustedProxies: %v %v", prefixes, bad)
	}

	// The process-wide default can be changed and restored.
	old := DefaultParseOptions()
	t.Cleanup(func() { SetDefaultParseOptions(old) })
	SetDefaultParseOptions(opts)
	if got := mustRecord(t, cf).ClientIP.String(); got != "198.51.100.7" {
		t.Errorf("after SetDefaultParseOptions: %s", got)
	}
}

func TestDurationUnits(t *testing.T) {
	rec := mustRecord(t, fixtureLine(t, "duration-units.log", 1))
	wantInt(t, "durationNs", rec.DurationNs, 1500000)
	if rec.DurationPrecision != PrecisionNanoseconds {
		t.Errorf("precision %s", rec.DurationPrecision)
	}
	out := mustContract(t, rec)
	wantInt(t, "durationMs", out.DurationMs, 1)
	wantInt(t, "originDurationMs", out.OriginDurationMs, 1)
	wantInt(t, "overheadMs", out.OverheadMs, 0)

	// Under a millisecond truncates to 0, never rounds up.
	out = mustContract(t, mustRecord(t, fixtureLine(t, "duration-units.log", 2)))
	wantInt(t, "sub-ms durationMs", out.DurationMs, 0)

	rec = mustRecord(t, fixtureLine(t, "duration-units.log", 3))
	wantInt(t, "common durationNs", rec.DurationNs, int64(time.Millisecond))
	if rec.DurationPrecision != PrecisionMilliseconds {
		t.Errorf("common precision %s", rec.DurationPrecision)
	}
	wantNil(t, "common originDuration", rec.OriginDurationNs)
	rec = mustRecord(t, fixtureLine(t, "duration-units.log", 4))
	wantInt(t, "0ms durationNs", rec.DurationNs, 0)
}

func TestParseNotTraefikAndMalformed(t *testing.T) {
	ResetParserMetrics()
	if rec, err := ParseRecord("hello world"); rec != nil || !errors.Is(err, ErrNotTraefikLog) {
		t.Errorf("plain text: %v %v", rec, err)
	}
	if rec, err := ParseRecord(`{"foo":1}`); rec != nil || !errors.Is(err, ErrNotTraefikLog) {
		t.Errorf("unrelated JSON: %v %v", rec, err)
	}
	cut := `192.0.2.10 - - [14/Dec/2026:10:00:01 +0000] "GET / HTTP/1.1" 200 17 "-" "-" 1 "r@file"`
	if _, err := ParseRecord(cut); !errors.Is(err, ErrMalformedCLF) {
		t.Errorf("cut common line: %v", err)
	}
	if legacy, err := ParseTraefikLog("hello world"); legacy != nil || err != nil {
		t.Errorf("legacy plain text: %v %v", legacy, err)
	}
	m := GetParserMetrics()
	if m.Unknown != 3 || m.Errors != 1 {
		t.Errorf("metrics %+v", m)
	}
}

func TestParseFieldsAbsentNotInvented(t *testing.T) {
	rec := mustRecord(t, fixtureLine(t, "fields-absent.log", 1))
	wantNil(t, "requestMethod", rec.RequestMethod)
	if !rec.StartUTC.IsZero() || !rec.HasIssue(IssueTimestampMissing) {
		t.Errorf("start %v issues %v", rec.StartUTC, rec.Issues)
	}
	rec = mustRecord(t, fixtureLine(t, "fields-zero.log", 1))
	if !rec.StartUTC.IsZero() || !rec.HasIssue(IssueTimestampMissing) {
		t.Errorf("Go zero time: start %v issues %v", rec.StartUTC, rec.Issues)
	}
	wantNil(t, "clientUsername", rec.ClientUsername)
	wantNil(t, "requestMethod", rec.RequestMethod)
}

func TestParseJSONDecoding(t *testing.T) {
	line := `{"Request\u0050ath":"/a\"b","RequestMethod":null,"RequestHost":"x","RequestHost":"y",` +
		`"extra":{"nested":[1,2,{"RequestPath":"/no"}]},"request_X-Test":"v\\1","origin_N":5,` +
		`"StartUTC":"2026-12-14T10:00:00Z","DownstreamStatus":200}`
	rec := mustRecord(t, line)
	wantText(t, "requestPath", rec.RequestPath, `/a"b`)
	wantNil(t, "requestMethod", rec.RequestMethod)
	wantText(t, "requestHost (last one wins)", rec.RequestHost, "y")
	if got := rec.Headers.Request["X-Test"]; got != `v\1` {
		t.Errorf("header %q", got)
	}
	if len(rec.Headers.Origin) != 0 {
		t.Errorf("non-string header kept: %v", rec.Headers.Origin)
	}
	for _, bad := range []string{
		`{"RequestPath":"/"} trailing`,
		`{"DownstreamStatus":1.5,"RequestPath":"/"}`,
		`{"DownstreamStatus":99999999999999999999,"RequestPath":"/"}`,
		`{"RequestPath":5}`,
		`[1,2]`,
	} {
		if _, err := ParseRecord(bad); err == nil {
			t.Errorf("%s: no error", bad)
		}
	}
	// Records stay correct when the decoder is reused for lines of any size.
	long := longFixtureLine(70000)
	first := mustRecord(t, long)
	_ = mustRecord(t, line)
	again := mustRecord(t, long)
	if *first.RequestPath != *again.RequestPath || !strings.HasPrefix(*again.RequestPath, "/seq/long-70000?pad=aaa") {
		t.Errorf("reused decoder changed a value")
	}
}
