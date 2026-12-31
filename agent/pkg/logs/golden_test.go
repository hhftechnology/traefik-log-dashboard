package logs

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// goldenLine is the parser's full result for one fixture line.
type goldenLine struct {
	N         int             `json:"n"`
	Result    string          `json:"result"`
	Error     string          `json:"error,omitempty"`
	Record    json.RawMessage `json:"record,omitempty"`
	LogRecord json.RawMessage `json:"logRecord,omitempty"`
}

func goldenPath(rel string) string {
	name := strings.ReplaceAll(strings.TrimSuffix(rel, ".gz"), "/", "__")
	name = strings.TrimSuffix(name, ".log")
	return filepath.Join(fixtureDir(), "golden", name+".json")
}

// clipJSON marshals v with long strings shortened, so the golden files stay
// small; the schema check runs on the full value first.
func clipJSON(tb testing.TB, v any) json.RawMessage {
	tb.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		tb.Fatal(err)
	}
	var tree any
	if err := json.Unmarshal(b, &tree); err != nil {
		tb.Fatal(err)
	}
	var walk func(any) any
	walk = func(x any) any {
		switch y := x.(type) {
		case string:
			return clip(y)
		case map[string]any:
			for k, v := range y {
				y[k] = walk(v)
			}
		case []any:
			for i, v := range y {
				y[i] = walk(v)
			}
		}
		return x
	}
	out, err := json.Marshal(walk(tree))
	if err != nil {
		tb.Fatal(err)
	}
	return out
}

func goldenFor(t *testing.T, schema *schemaSet, rel string, lines []string) []goldenLine {
	t.Helper()
	out := make([]goldenLine, 0, len(lines))
	for i, line := range lines {
		g := goldenLine{N: i + 1}
		rec, err := ParseRecord(line)
		switch {
		case errors.Is(err, ErrNotTraefikLog), err == nil && rec == nil:
			g.Result = "skipped"
		case err != nil:
			g.Result, g.Error = "error", err.Error()
		default:
			g.Result = string(rec.Kind)
			g.Record = clipJSON(t, rec)
			if lr, ok := rec.LogRecord(); ok {
				full, err := json.Marshal(lr)
				if err != nil {
					t.Fatal(err)
				}
				var doc any
				if err := json.Unmarshal(full, &doc); err != nil {
					t.Fatal(err)
				}
				if errs := schema.validate("log.schema.json#/$defs/LogRecord", doc); len(errs) > 0 {
					t.Errorf("%s line %d: LogRecord breaks the contract: %s", rel, i+1, strings.Join(errs, "; "))
				}
				g.LogRecord = clipJSON(t, lr)
			}
		}
		out = append(out, g)
	}
	return out
}

func TestParseFixturesGolden(t *testing.T) {
	schema := loadSchemaSet(t, filepath.Dir(logRecordSchema))
	files := fixtureDataFiles(t)
	if len(files) == 0 {
		t.Fatal("no fixture files")
	}
	seen := map[string]bool{}
	check := func(rel string, lines []string) {
		path := goldenPath(rel)
		seen[filepath.Base(path)] = true
		got := goldenFor(t, schema, rel, lines)
		gotJSON, err := json.MarshalIndent(got, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		gotJSON = append(gotJSON, '\n')
		if *updateFixtures {
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, gotJSON, 0o644); err != nil {
				t.Fatal(err)
			}
			return
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Errorf("%s: no golden file (run with -args -update after review): %v", rel, err)
			return
		}
		if string(want) != string(gotJSON) {
			var w []goldenLine
			_ = json.Unmarshal(want, &w)
			for i := range got {
				g, _ := json.Marshal(got[i])
				var wj []byte
				if i < len(w) {
					wj, _ = json.Marshal(w[i])
				}
				if string(g) != string(wj) {
					t.Errorf("%s line %d:\n got  %s\n want %s", rel, i+1, g, wj)
				}
			}
			if len(w) != len(got) {
				t.Errorf("%s: %d lines, golden has %d", rel, len(got), len(w))
			}
		}
	}
	for _, rel := range files {
		_, content := fixtureContent(t, rel)
		check(rel, splitFixtureLines(content))
	}
	check(fmt.Sprintf("generated/long-%d", longGeneratedSize), []string{longFixtureLine(longGeneratedSize)})

	if *updateFixtures {
		return
	}
	entries, err := os.ReadDir(filepath.Join(fixtureDir(), "golden"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if !seen[e.Name()] {
			t.Errorf("golden/%s has no fixture", e.Name())
		}
	}
}

// --- a small JSON Schema checker for the keywords the contract uses ----------

type schemaSet struct {
	docs map[string]any
}

func loadSchemaSet(tb testing.TB, dir string) *schemaSet {
	tb.Helper()
	s := &schemaSet{docs: map[string]any{}}
	paths, err := filepath.Glob(filepath.Join(dir, "*.schema.json"))
	if err != nil || len(paths) == 0 {
		tb.Fatalf("no schemas in %s: %v", dir, err)
	}
	for _, p := range paths {
		var doc any
		readJSONFile(tb, p, &doc)
		s.docs[filepath.Base(p)] = doc
	}
	return s
}

var knownKeywords = map[string]bool{
	"type": true, "enum": true, "required": true, "additionalProperties": true, "properties": true,
	"$ref": true, "oneOf": true, "minimum": true, "maximum": true, "minLength": true, "pattern": true,
	"description": true, "format": true, "title": true, "$defs": true, "$schema": true, "$id": true,
	"examples": true,
}

// resolve returns the schema a reference names, as "file#/pointer".
func (s *schemaSet) resolve(ref, base string) (any, string, error) {
	file, pointer, _ := strings.Cut(ref, "#")
	if file == "" {
		file = base
	}
	node, ok := s.docs[file]
	if !ok {
		return nil, "", fmt.Errorf("unknown schema file %s", file)
	}
	for _, part := range strings.Split(strings.Trim(pointer, "/"), "/") {
		if part == "" {
			continue
		}
		m, ok := node.(map[string]any)
		if !ok {
			return nil, "", fmt.Errorf("bad pointer %s", ref)
		}
		if node, ok = m[part]; !ok {
			return nil, "", fmt.Errorf("missing %s in %s", part, ref)
		}
	}
	return node, file, nil
}

func (s *schemaSet) validate(ref string, doc any) []string {
	schema, file, err := s.resolve(ref, "")
	if err != nil {
		return []string{err.Error()}
	}
	var errs []string
	s.check(schema, file, doc, "$", &errs)
	return errs
}

func jsonType(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case string:
		return "string"
	case float64:
		if x == math.Trunc(x) {
			return "integer"
		}
		return "number"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	}
	return "unknown"
}

func typeMatches(want string, v any) bool {
	got := jsonType(v)
	return got == want || (want == "number" && got == "integer")
}

func (s *schemaSet) check(schemaNode any, file string, v any, at string, errs *[]string) {
	sch, ok := schemaNode.(map[string]any)
	if !ok {
		*errs = append(*errs, at+": schema is not an object")
		return
	}
	for k := range sch {
		if !knownKeywords[k] {
			*errs = append(*errs, fmt.Sprintf("%s: checker does not know keyword %q", at, k))
		}
	}
	fail := func(format string, args ...any) { *errs = append(*errs, at+": "+fmt.Sprintf(format, args...)) }

	if ref, ok := sch["$ref"].(string); ok {
		target, tfile, err := s.resolve(ref, file)
		if err != nil {
			fail("%v", err)
			return
		}
		s.check(target, tfile, v, at, errs)
	}
	if alts, ok := sch["oneOf"].([]any); ok {
		matched := 0
		for _, alt := range alts {
			var sub []string
			s.check(alt, file, v, at, &sub)
			if len(sub) == 0 {
				matched++
			}
		}
		if matched != 1 {
			fail("matches %d of oneOf, want 1", matched)
		}
	}
	if t, ok := sch["type"]; ok {
		var types []string
		switch x := t.(type) {
		case string:
			types = []string{x}
		case []any:
			for _, y := range x {
				types = append(types, y.(string))
			}
		}
		okType := false
		for _, want := range types {
			okType = okType || typeMatches(want, v)
		}
		if !okType {
			fail("type %s, want %v", jsonType(v), types)
			return
		}
	}
	if enum, ok := sch["enum"].([]any); ok {
		found := false
		for _, e := range enum {
			found = found || e == v
		}
		if !found {
			fail("%v is not in %v", v, enum)
		}
	}
	if str, isString := v.(string); isString {
		if min, ok := sch["minLength"].(float64); ok && float64(len([]rune(str))) < min {
			fail("shorter than %v", min)
		}
		if p, ok := sch["pattern"].(string); ok && !regexp.MustCompile(p).MatchString(str) {
			fail("%q does not match %s", str, p)
		}
	}
	if num, isNum := v.(float64); isNum {
		if min, ok := sch["minimum"].(float64); ok && num < min {
			fail("%v is below %v", num, min)
		}
		if max, ok := sch["maximum"].(float64); ok && num > max {
			fail("%v is above %v", num, max)
		}
	}
	obj, isObj := v.(map[string]any)
	if !isObj {
		return
	}
	if req, ok := sch["required"].([]any); ok {
		for _, r := range req {
			if _, present := obj[r.(string)]; !present {
				fail("missing required %s", r)
			}
		}
	}
	props, _ := sch["properties"].(map[string]any)
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if p, ok := props[k]; ok {
			s.check(p, file, obj[k], at+"."+k, errs)
			continue
		}
		switch ap := sch["additionalProperties"].(type) {
		case bool:
			if !ap {
				fail("unexpected property %s", k)
			}
		case map[string]any:
			s.check(ap, file, obj[k], at+"."+k, errs)
		}
	}
}

func TestSchemaCheckerRejects(t *testing.T) {
	schema := loadSchemaSet(t, filepath.Dir(logRecordSchema))
	rec := mustRecord(t, fixtureLine(t, "ipv6-json.log", 1))
	lr, _ := rec.LogRecord()
	b, _ := json.Marshal(lr)
	var good map[string]any
	_ = json.Unmarshal(b, &good)
	if errs := schema.validate("log.schema.json#/$defs/LogRecord", good); len(errs) > 0 {
		t.Fatalf("good record rejected: %v", errs)
	}
	for name, mutate := range map[string]func(map[string]any){
		"extra field":     func(m map[string]any) { m["extra"] = 1 },
		"missing field":   func(m map[string]any) { delete(m, "routerName") },
		"bad port":        func(m map[string]any) { m["clientPort"] = 0.0 },
		"bad timestamp":   func(m map[string]any) { m["timestamp"] = "2026-12-14T10:00:00Z" },
		"empty string":    func(m map[string]any) { m["routerName"] = "" },
		"negative size":   func(m map[string]any) { m["downstreamContentBytes"] = -1.0 },
		"unknown format":  func(m map[string]any) { m["format"] = "xml" },
		"status too high": func(m map[string]any) { m["downstreamStatus"] = 1000.0 },
	} {
		doc := map[string]any{}
		_ = json.Unmarshal(b, &doc)
		mutate(doc)
		if errs := schema.validate("log.schema.json#/$defs/LogRecord", doc); len(errs) == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
}
