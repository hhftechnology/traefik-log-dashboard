package traefik

import (
	"path/filepath"
	"testing"
)

func TestParseLogUnusableLines(t *testing.T) {
	for _, line := range []string{"", "free text"} {
		if rec, err := ParseLog(line); rec != nil || err != nil {
			t.Errorf("ParseLog(%q) = %v, %v; want nothing", line, rec, err)
		}
	}
	for _, line := range []string{`{"Duration":`, `{"DownstreamStatus":"ok"}`} {
		if rec, err := ParseLog(line); rec != nil || err == nil {
			t.Errorf("ParseLog(%q) = %v, %v; want an error", line, rec, err)
		}
	}
}

func TestParseCLFClient(t *testing.T) {
	rec, err := ParseLog(`192.0.2.1:4711 - alice [15/Jan/2026:12:00:02 +0000] "GET / HTTP/1.1" 200 10 "https://example.com/" "-" 1 "rt" "http://192.0.2.9" 7ms`)
	if err != nil || rec == nil {
		t.Fatalf("got %v, %v", rec, err)
	}
	if rec.ClientHost != "192.0.2.1" || rec.ClientPort != "4711" || rec.ClientUsername != "alice" ||
		rec.RequestReferer != "https://example.com/" || rec.RequestUserAgent != "" {
		t.Errorf("record %+v", rec)
	}
}

func TestLogLevels(t *testing.T) {
	for level, want := range map[string]string{
		"ERROR": "error", "level=warning": "warning", "Info": "info", "DEBUG": "debug", "odd": "unknown",
	} {
		if got := (&ErrorLog{Level: level}).GetLogLevel(); got != want {
			t.Errorf("level %q reads as %s, want %s", level, got, want)
		}
	}
	if e, err := ParseErrorLog(""); e != nil || err != nil {
		t.Errorf("an empty line gave %v, %v", e, err)
	}
}

func TestReadersReportAMissingFile(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "none")
	if _, err := ReadAccessLog(missing, 5); err == nil {
		t.Error("ReadAccessLog gave no error")
	}
	if _, err := ReadErrorLog(missing, 5); err == nil {
		t.Error("ReadErrorLog gave no error")
	}
	if got, err := ReadAccessLog(missing, 0); err != nil || len(got) != 0 {
		t.Errorf("reading no lines opened the file: %v, %v", got, err)
	}
}
