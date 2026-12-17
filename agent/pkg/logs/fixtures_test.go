package logs

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

var updateFixtures = flag.Bool("update", false, "rewrite the fixture manifest, characterization and long-line files")

const (
	fixtureRoot = "testdata/traefik"
	// fixtureTag is the one Traefik release the fixtures are written for.
	fixtureTag = "v3.8.2"
	// longGeneratedSize is built at test time; files over 1 MiB are not committed.
	longGeneratedSize = 1 << 20
	logRecordSchema   = "../../../api/events/log.schema.json"
)

// realFixtureFiles are written by gen.sh from a disposable Traefik.
var realFixtureFiles = []string{
	"common/access.log",
	"error/traefik.common.log",
	"error/traefik.json.log",
	"genericclf/access.log",
	"json/access-drop.log",
	"json/access-redact.log",
	"json/access.log",
	"multi/access.log",
	"multi/access.log.1",
	"rotated/access.log.1.gz",
}

// syntheticCases each have their own file in synthetic/.
var syntheticCases = []string{
	"bad-timestamp", "crlf", "custom-client-ip-headers", "dash-fields", "duration-units",
	"error-log-console", "error-log-json", "escaped-quote", "fields-absent", "fields-zero",
	"gzip-rotated", "invalid-utf8", "ipv4-mapped", "ipv6-clf", "ipv6-json", "malformed-json",
	"missing-origin", "out-of-range-status", "partial-tail", "redacted", "status-zero", "xff-list",
}

// longLineSizes are committed as synthetic/long-<n>.log, one line each.
var longLineSizes = []int{8191, 8192, 8193, 65536}

type fixtureManifest struct {
	Tag           string        `json:"tag"`
	Release       string        `json:"release"`
	ComposeSHA256 string        `json:"compose_sha256"`
	ConfigSHA256  string        `json:"config_sha256"`
	Real          fixtureRun    `json:"real"`
	Files         []fixtureFile `json:"files"`
}

type fixtureRun struct {
	Status            string `json:"status"`
	Note              string `json:"note,omitempty"`
	GeneratedAt       string `json:"generated_at,omitempty"`
	ClientAbortStatus string `json:"client_abort_status,omitempty"`
}

type fixtureFile struct {
	Path     string `json:"path"`
	Source   string `json:"source"`
	SHA256   string `json:"sha256"`
	Lines    int    `json:"lines"`
	Rotation string `json:"rotation,omitempty"`
}

func fixtureDir() string { return filepath.Join(fixtureRoot, fixtureTag) }

// longFixtureLine is a JSON access line of exactly n bytes, without the newline.
func longFixtureLine(n int) string {
	prefix := `{"DownstreamStatus":200,"RequestMethod":"GET","RequestPath":"/seq/long-` + strconv.Itoa(n) + `?pad=`
	suffix := `","StartUTC":"2026-12-14T10:00:00Z","level":"info","msg":"","time":"2026-12-14T10:00:00Z"}`
	return prefix + strings.Repeat("a", n-len(prefix)-len(suffix)) + suffix
}

// fixtureContent returns a fixture's bytes, decompressed for .gz files.
func fixtureContent(tb testing.TB, rel string) (raw, content []byte) {
	tb.Helper()
	raw, err := os.ReadFile(filepath.Join(fixtureDir(), rel))
	if err != nil {
		tb.Fatal(err)
	}
	if !strings.HasSuffix(rel, ".gz") {
		return raw, raw
	}
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		tb.Fatalf("%s: %v", rel, err)
	}
	content, err = io.ReadAll(zr)
	if err != nil {
		tb.Fatalf("%s: %v", rel, err)
	}
	return raw, content
}

// splitFixtureLines splits like the agent's reader: on \n, with \r\n trimmed.
// A last line without \n is kept.
func splitFixtureLines(data []byte) []string {
	if len(data) == 0 {
		return nil
	}
	parts := bytes.Split(data, []byte("\n"))
	if len(parts[len(parts)-1]) == 0 {
		parts = parts[:len(parts)-1]
	}
	lines := make([]string, len(parts))
	for i, p := range parts {
		lines[i] = strings.TrimRight(string(p), "\r")
	}
	return lines
}

// fixtureDataFiles lists the fixture data files on disk, relative to the tag directory.
func fixtureDataFiles(tb testing.TB) []string {
	tb.Helper()
	var files []string
	err := filepath.WalkDir(fixtureDir(), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(fixtureDir(), path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel == "config" || rel == "golden" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.Contains(rel, "/") && strings.HasSuffix(rel, ".json") {
			return nil
		}
		files = append(files, rel)
		return nil
	})
	if err != nil {
		tb.Fatal(err)
	}
	sort.Strings(files)
	return files
}

func readJSONFile(tb testing.TB, path string, into any) {
	tb.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		tb.Fatal(err)
	}
	if err := json.Unmarshal(data, into); err != nil {
		tb.Fatalf("%s: %v", path, err)
	}
}

func writeJSONFile(tb testing.TB, path string, value any) {
	tb.Helper()
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		tb.Fatal(err)
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o644); err != nil {
		tb.Fatal(err)
	}
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// configSHA256 hashes every file in config/ by name and content.
func configSHA256(tb testing.TB) string {
	tb.Helper()
	dir := filepath.Join(fixtureDir(), "config")
	entries, err := os.ReadDir(dir)
	if err != nil {
		tb.Fatal(err)
	}
	h := sha256.New()
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			tb.Fatal(err)
		}
		_, _ = fmt.Fprintf(h, "%s\x00%d\x00", e.Name(), len(data))
		h.Write(data)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// composeSHA256 hashes compose.fixtures.yml, which pins every image by digest.
// The image references live only there, where dependency updates find them.
func composeSHA256(tb testing.TB) string {
	tb.Helper()
	data, err := os.ReadFile(filepath.Join(fixtureRoot, "compose.fixtures.yml"))
	if err != nil {
		tb.Fatal(err)
	}
	return sha256Hex(data)
}

func rotationNote(rel string) string {
	switch rel {
	case "multi/access.log.1":
		return "renamed while Traefik wrote to it, then USR1 (requests 1-120)"
	case "multi/access.log":
		return "reopened after USR1 (requests 121-200)"
	case "rotated/access.log.1.gz":
		return "gzip of multi/access.log.1"
	}
	return ""
}

func updateManifest(tb testing.TB, path string, m *fixtureManifest) {
	tb.Helper()
	for _, n := range longLineSizes {
		file := filepath.Join(fixtureDir(), "synthetic", fmt.Sprintf("long-%d.log", n))
		if err := os.WriteFile(file, []byte(longFixtureLine(n)+"\n"), 0o644); err != nil {
			tb.Fatal(err)
		}
	}
	m.ComposeSHA256 = composeSHA256(tb)
	m.ConfigSHA256 = configSHA256(tb)
	m.Files = nil
	realCount := 0
	for _, rel := range fixtureDataFiles(tb) {
		raw, content := fixtureContent(tb, rel)
		source := "synthetic"
		if slices.Contains(realFixtureFiles, rel) {
			source = "real"
			realCount++
		}
		m.Files = append(m.Files, fixtureFile{Path: rel, Source: source, SHA256: sha256Hex(raw),
			Lines: len(splitFixtureLines(content)), Rotation: rotationNote(rel)})
	}
	if realCount == len(realFixtureFiles) {
		m.Real.Status, m.Real.Note = "generated", ""
	}
	if v := os.Getenv("FIXTURE_GENERATED_AT"); v != "" {
		m.Real.GeneratedAt = v
	}
	if v := os.Getenv("FIXTURE_ABORT_STATUS"); v != "" {
		m.Real.ClientAbortStatus = v
	}
	writeJSONFile(tb, path, m)
}

func TestFixtureManifestChecksums(t *testing.T) {
	path := filepath.Join(fixtureDir(), "manifest.json")
	var m fixtureManifest
	readJSONFile(t, path, &m)
	if *updateFixtures {
		updateManifest(t, path, &m)
	}

	if m.Tag != fixtureTag {
		t.Fatalf("manifest tag %q, tests expect %q", m.Tag, fixtureTag)
	}
	tags, err := os.ReadDir(fixtureRoot)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range tags {
		if e.IsDir() && e.Name() != fixtureTag {
			t.Errorf("%s: only the latest Traefik tag keeps fixtures; remove %s", fixtureRoot, e.Name())
		}
	}
	if got := composeSHA256(t); got != m.ComposeSHA256 {
		t.Errorf("compose_sha256 is %s, compose.fixtures.yml hashes to %s: regenerate the fixtures for the new images", m.ComposeSHA256, got)
	}
	if got := configSHA256(t); got != m.ConfigSHA256 {
		t.Errorf("config_sha256 is %s, config/ hashes to %s", m.ConfigSHA256, got)
	}

	listed := map[string]bool{}
	for _, f := range m.Files {
		listed[f.Path] = true
		raw, content := fixtureContent(t, f.Path)
		if got := sha256Hex(raw); got != f.SHA256 {
			t.Errorf("%s: sha256 %s, manifest says %s", f.Path, got, f.SHA256)
		}
		if got := len(splitFixtureLines(content)); got != f.Lines {
			t.Errorf("%s: %d lines, manifest says %d", f.Path, got, f.Lines)
		}
		if want := slices.Contains(realFixtureFiles, f.Path); want != (f.Source == "real") {
			t.Errorf("%s: source %q does not match where the file belongs", f.Path, f.Source)
		}
	}
	for _, rel := range fixtureDataFiles(t) {
		if !listed[rel] {
			t.Errorf("%s is not in manifest.json", rel)
		}
	}

	for _, c := range syntheticCases {
		if !listed["synthetic/"+c+".log"] && !listed["synthetic/"+c+".log.gz"] {
			t.Errorf("synthetic case %s has no file", c)
		}
	}
	for _, n := range longLineSizes {
		rel := fmt.Sprintf("synthetic/long-%d.log", n)
		_, content := fixtureContent(t, rel)
		if string(content) != longFixtureLine(n)+"\n" {
			t.Errorf("%s does not hold one line of exactly %d bytes", rel, n)
		}
	}
	if n := len(longFixtureLine(longGeneratedSize)); n != longGeneratedSize {
		t.Errorf("generated long line is %d bytes, want %d", n, longGeneratedSize)
	}

	realPresent := 0
	for _, rel := range realFixtureFiles {
		if listed[rel] {
			realPresent++
		}
	}
	switch {
	case m.Real.Status == "pending" && realPresent != 0:
		t.Errorf("real fixtures are marked pending but %d of them exist", realPresent)
	case m.Real.Status == "generated" && realPresent != len(realFixtureFiles):
		t.Errorf("real fixtures are marked generated but only %d of %d exist", realPresent, len(realFixtureFiles))
	case m.Real.Status != "pending" && m.Real.Status != "generated":
		t.Errorf("real.status %q is neither pending nor generated", m.Real.Status)
	}
}

type characterization struct {
	Note  string     `json:"note"`
	Files []charFile `json:"files"`
}

type charFile struct {
	Path  string     `json:"path"`
	Lines []charLine `json:"lines"`
}

type charLine struct {
	N      int         `json:"n"`
	Bytes  int         `json:"bytes"`
	Result string      `json:"result"`
	Error  string      `json:"error,omitempty"`
	Record *charRecord `json:"record,omitempty"`
}

// charRecord holds the key fields of today's parse result. StartUTC "now()"
// means the parser used the clock instead of the line.
type charRecord struct {
	StartUTC              string `json:"StartUTC"`
	ClientHost            string `json:"ClientHost"`
	ClientAddr            string `json:"ClientAddr"`
	ClientPort            string `json:"ClientPort"`
	RequestMethod         string `json:"RequestMethod"`
	RequestPath           string `json:"RequestPath"`
	RequestProtocol       string `json:"RequestProtocol"`
	DownstreamStatus      int    `json:"DownstreamStatus"`
	OriginStatus          int    `json:"OriginStatus"`
	DownstreamContentSize int64  `json:"DownstreamContentSize"`
	OriginContentSize     int64  `json:"OriginContentSize"`
	Duration              int64  `json:"Duration"`
	RouterName            string `json:"RouterName"`
	ServiceURL            string `json:"ServiceURL"`
	RequestUserAgent      string `json:"RequestUserAgent"`
	RequestReferer        string `json:"RequestReferer"`
	Level                 string `json:"level"`
	Msg                   string `json:"msg"`
}

func clip(s string) string {
	if len(s) <= 96 {
		return s
	}
	return fmt.Sprintf("%s...(%d bytes)", s[:64], len(s))
}

func characterize(line string, start time.Time) charLine {
	out := charLine{Bytes: len(line)}
	rec, err := ParseTraefikLog(line)
	switch {
	case err != nil:
		out.Result, out.Error = "error", err.Error()
	case rec == nil:
		out.Result = "skipped"
	default:
		out.Result = "record"
		ts := ""
		if !rec.StartUTC.IsZero() {
			ts = rec.StartUTC.UTC().Format(time.RFC3339Nano)
		}
		if !rec.StartUTC.Before(start) {
			ts = "now()"
		}
		out.Record = &charRecord{StartUTC: ts, ClientHost: clip(rec.ClientHost), ClientAddr: clip(rec.ClientAddr),
			ClientPort: rec.ClientPort, RequestMethod: rec.RequestMethod, RequestPath: clip(rec.RequestPath),
			RequestProtocol: rec.RequestProtocol, DownstreamStatus: rec.DownstreamStatus, OriginStatus: rec.OriginStatus,
			DownstreamContentSize: rec.DownstreamContentSize, OriginContentSize: rec.OriginContentSize,
			Duration: rec.Duration, RouterName: rec.RouterName, ServiceURL: rec.ServiceURL,
			RequestUserAgent: clip(rec.RequestUserAgent), RequestReferer: clip(rec.RequestReferer),
			Level: rec.Level, Msg: rec.Msg}
	}
	return out
}

func TestFixtureCharacterization(t *testing.T) {
	start := time.Now()
	var m fixtureManifest
	readJSONFile(t, filepath.Join(fixtureDir(), "manifest.json"), &m)

	got := characterization{Note: "What ParseTraefikLog returns today for every fixture line. " +
		"Rewrite with go test -run TestFixture ./pkg/logs/ -args -update after a reviewed parser change."}
	for _, f := range m.Files {
		_, content := fixtureContent(t, f.Path)
		cf := charFile{Path: f.Path}
		for i, line := range splitFixtureLines(content) {
			cl := characterize(line, start)
			cl.N = i + 1
			cf.Lines = append(cf.Lines, cl)
		}
		got.Files = append(got.Files, cf)
	}
	long := characterize(longFixtureLine(longGeneratedSize), start)
	long.N = 1
	got.Files = append(got.Files, charFile{Path: fmt.Sprintf("generated/long-%d", longGeneratedSize), Lines: []charLine{long}})

	path := filepath.Join(fixtureDir(), "characterization.json")
	if *updateFixtures {
		writeJSONFile(t, path, got)
		return
	}
	var want characterization
	readJSONFile(t, path, &want)
	wantFiles := map[string]charFile{}
	for _, f := range want.Files {
		wantFiles[f.Path] = f
	}
	if len(want.Files) != len(got.Files) {
		t.Errorf("characterization lists %d files, fixtures have %d", len(want.Files), len(got.Files))
	}
	for _, f := range got.Files {
		w, ok := wantFiles[f.Path]
		if !ok {
			t.Errorf("%s: missing from characterization.json", f.Path)
			continue
		}
		if len(w.Lines) != len(f.Lines) {
			t.Errorf("%s: %d lines, characterization has %d", f.Path, len(f.Lines), len(w.Lines))
			continue
		}
		for i := range f.Lines {
			g, _ := json.Marshal(f.Lines[i])
			e, _ := json.Marshal(w.Lines[i])
			if !bytes.Equal(g, e) {
				t.Errorf("%s line %d:\n got  %s\n want %s", f.Path, i+1, g, e)
			}
		}
	}
}

type knownGaps struct {
	Note  string     `json:"note"`
	Gaps  []knownGap `json:"gaps"`
	Fixed []knownGap `json:"fixed"`
}

type knownGap struct {
	Name    string    `json:"name"`
	Summary string    `json:"summary"`
	Cases   []gapCase `json:"cases"`
}

type gapCase struct {
	Path string `json:"path"`
	Line int    `json:"line"`
}

// emptyOrAbsent reports whether a JSON line leaves out key or sets it to "".
func emptyOrAbsent(line, key string) bool {
	var raw map[string]any
	if json.Unmarshal([]byte(line), &raw) != nil {
		return false
	}
	v, ok := raw[key]
	return !ok || v == ""
}

func skippedSilently(_ string, rec *TraefikLog, err error) bool { return rec == nil && err == nil }

// gapDetectors return true while the parser still shows the gap on a line.
var gapDetectors = map[string]func(line string, rec *TraefikLog, err error) bool{
	"clf-status-zero-dropped":        skippedSilently,
	"clf-dash-request-dropped":       skippedSilently,
	"clf-xff-list-dropped":           skippedSilently,
	"error-log-console-unclassified": skippedSilently,
	"clf-escaped-quote-broken": func(_ string, rec *TraefikLog, _ error) bool {
		return rec == nil || !strings.Contains(rec.RequestUserAgent+rec.RequestReferer, `"`)
	},
	"bad-timestamp-becomes-now": func(_ string, rec *TraefikLog, _ error) bool {
		return rec != nil && time.Since(rec.StartUTC).Abs() < time.Hour
	},
	"status-out-of-range-coerced": func(_ string, rec *TraefikLog, _ error) bool {
		return rec != nil && (rec.DownstreamStatus == 0 || rec.OriginStatus == rec.DownstreamStatus)
	},
	"json-status-zero-overwritten": func(_ string, rec *TraefikLog, _ error) bool {
		return rec != nil && rec.DownstreamStatus != 0
	},
	"missing-origin-invented": func(_ string, rec *TraefikLog, _ error) bool {
		return rec != nil && (rec.OriginStatus != 0 || rec.OriginContentSize != 0)
	},
	"clf-origin-copied-from-downstream": func(_ string, rec *TraefikLog, _ error) bool {
		return rec != nil && rec.OriginStatus == rec.DownstreamStatus && rec.OriginStatus != 0
	},
	"missing-method-path-invented": func(line string, rec *TraefikLog, _ error) bool {
		return rec != nil && ((emptyOrAbsent(line, "RequestMethod") && rec.RequestMethod != "") ||
			(emptyOrAbsent(line, "RequestPath") && rec.RequestPath != ""))
	},
	"error-log-json-as-request": func(_ string, rec *TraefikLog, _ error) bool { return rec != nil && rec.Msg == "" },
	"clienthost-xff-list-unsplit": func(_ string, rec *TraefikLog, _ error) bool {
		return rec != nil && strings.Contains(rec.ClientHost, ",")
	},
}

func TestFixtureKnownGaps(t *testing.T) {
	var gaps knownGaps
	readJSONFile(t, filepath.Join(fixtureDir(), "known-gaps.json"), &gaps)
	if len(gaps.Fixed) == 0 {
		t.Fatal("known-gaps.json lists no fixed gap")
	}
	check := func(g knownGap, wantGap bool) {
		detect, ok := gapDetectors[g.Name]
		if !ok {
			t.Errorf("gap %s has no detector", g.Name)
			return
		}
		if len(g.Cases) == 0 {
			t.Errorf("gap %s lists no fixture case", g.Name)
		}
		for _, c := range g.Cases {
			_, content := fixtureContent(t, c.Path)
			lines := splitFixtureLines(content)
			if c.Line < 1 || c.Line > len(lines) {
				t.Errorf("gap %s: %s has no line %d", g.Name, c.Path, c.Line)
				continue
			}
			line := lines[c.Line-1]
			rec, err := ParseTraefikLog(line)
			switch got := detect(line, rec, err); {
			case wantGap && !got:
				t.Errorf("gap %s no longer shows on %s line %d: move it to \"fixed\" in known-gaps.json", g.Name, c.Path, c.Line)
			case !wantGap && got:
				t.Errorf("fixed gap %s is back on %s line %d", g.Name, c.Path, c.Line)
			}
		}
	}
	for _, g := range gaps.Gaps {
		check(g, true)
	}
	for _, g := range gaps.Fixed {
		check(g, false)
	}
}

// logRecordKeys maps each nullable LogRecord field to the Traefik JSON key it comes from.
var logRecordKeys = map[string]string{
	"timestamp": "StartUTC", "clientHost": "ClientHost", "clientAddr": "ClientAddr", "clientPort": "ClientPort",
	"clientUsername": "ClientUsername", "requestMethod": "RequestMethod", "requestScheme": "RequestScheme",
	"requestProtocol": "RequestProtocol", "requestHost": "RequestHost", "requestPort": "RequestPort",
	"requestAddr": "RequestAddr", "requestPath": "RequestPath", "downstreamStatus": "DownstreamStatus",
	"originStatus": "OriginStatus", "durationMs": "Duration", "originDurationMs": "OriginDuration",
	"overheadMs": "Overhead", "requestContentBytes": "RequestContentSize", "originContentBytes": "OriginContentSize",
	"downstreamContentBytes": "DownstreamContentSize", "requestCount": "RequestCount", "retryAttempts": "RetryAttempts",
	"entryPointName": "entryPointName", "routerName": "RouterName", "serviceName": "ServiceName",
	"serviceUrl": "ServiceURL", "serviceAddr": "ServiceAddr",
}

func nullableProperties(tb testing.TB) []string {
	tb.Helper()
	var schema struct {
		Defs struct {
			LogRecord struct {
				Properties map[string]json.RawMessage `json:"properties"`
			} `json:"LogRecord"`
		} `json:"$defs"`
	}
	readJSONFile(tb, logRecordSchema, &schema)
	var names []string
	for name, raw := range schema.Defs.LogRecord.Properties {
		if bytes.Contains(raw, []byte(`"null"`)) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

func isZeroJSON(v any) bool {
	switch x := v.(type) {
	case string:
		return x == "" || x == "-" || x == "0001-01-01T00:00:00Z"
	case float64:
		return x == 0
	}
	return false
}

// TestFixtureNullableCoverage checks that every LogRecord field the schema
// lets be null has a JSON access fixture without it and one with it at zero.
func TestFixtureNullableCoverage(t *testing.T) {
	var m fixtureManifest
	readJSONFile(t, filepath.Join(fixtureDir(), "manifest.json"), &m)
	absent, zero := map[string]bool{}, map[string]bool{}
	for _, f := range m.Files {
		_, content := fixtureContent(t, f.Path)
		for _, line := range splitFixtureLines(content) {
			var raw map[string]any
			if json.Unmarshal([]byte(line), &raw) != nil {
				continue
			}
			if _, isErrorLog := raw["message"]; isErrorLog {
				continue
			}
			for _, key := range logRecordKeys {
				v, ok := raw[key]
				if !ok {
					absent[key] = true
				} else if isZeroJSON(v) {
					zero[key] = true
				}
			}
		}
	}
	nullable := nullableProperties(t)
	if len(nullable) == 0 {
		t.Fatalf("%s: no nullable LogRecord fields found", logRecordSchema)
	}
	for _, field := range nullable {
		key, ok := logRecordKeys[field]
		if !ok {
			t.Errorf("LogRecord field %s is nullable but has no Traefik key in logRecordKeys", field)
			continue
		}
		if !absent[key] {
			t.Errorf("no JSON fixture leaves out %s (LogRecord %s)", key, field)
		}
		if !zero[key] {
			t.Errorf("no JSON fixture has %s at zero (LogRecord %s)", key, field)
		}
	}
}

// fixtureSeedLines returns every committed fixture line, for the fuzz target.
func fixtureSeedLines(tb testing.TB) []string {
	tb.Helper()
	var lines []string
	for _, rel := range fixtureDataFiles(tb) {
		_, content := fixtureContent(tb, rel)
		lines = append(lines, splitFixtureLines(content)...)
	}
	return lines
}
