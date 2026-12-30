package releases

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fixtures are api/release/fixtures, shared with the schema's test
// (api/tools/validate) and the release script's validator (T26.1).
const fixtures = "../../../api/release/fixtures"

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(fixtures, name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestValidManifest(t *testing.T) {
	m, err := Parse(fixture(t, "valid"))
	if err != nil {
		t.Fatalf("valid fixture refused: %v", err)
	}
	if m.Version != "v4.0.1" || m.Previous == nil || len(m.CLI.Files) != 11 || len(m.Images.Agent.Platforms) != 3 {
		t.Errorf("parsed %+v", m)
	}
}

func TestMalformedManifest(t *testing.T) {
	_, err := Parse(fixture(t, "malformed"))
	if err == nil {
		t.Fatal("malformed fixture accepted")
	}
	for _, want := range []string{"/version: missing", "/images/agent/digest:"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %q", err, want)
		}
	}
}

// TestMismatchedVersionsRoundTrip (#227): a manifest whose package, API and
// Traefik versions differ keeps each in its own field through a parse and a
// write.
func TestMismatchedVersionsRoundTrip(t *testing.T) {
	raw := fixture(t, "mismatched-versions")
	m, err := Parse(raw)
	if err != nil {
		t.Fatalf("mismatched fixture refused: %v", err)
	}
	if m.Version != "v4.0.0" || m.APIVersion != "1" || m.Traefik.Tag != "v3.8.2" || m.Previous != nil {
		t.Errorf("versions %q, API %q, Traefik %q, previous %v", m.Version, m.APIVersion, m.Traefik.Tag, m.Previous)
	}
	out, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(append(out, '\n'), raw) {
		t.Errorf("round trip changed the manifest:\n%s", out)
	}
}

func TestManifestRules(t *testing.T) {
	valid := string(fixture(t, "valid"))
	for _, tc := range []struct{ name, from, to, want string }{
		{"unknown field", `"schemaVersion": 1,`, `"schemaVersion": 1, "run": "rm -rf /",`, "unknown field"},
		{"schema version", `"schemaVersion": 1,`, `"schemaVersion": 2,`, "/schemaVersion"},
		{"version without v", `"version": "v4.0.1"`, `"version": "4.0.1"`, "/version"},
		{"short revision", `"revision": "7ff04bd696ce456d9359016a97cd4e717a34b316"`, `"revision": "7ff04bd"`, "/revision"},
		{"platform", `"platform": "linux/arm64"`, `"platform": "windows/amd64"`, "platform"},
		{"cli hash", `"compatibility"`, `"compatibilityX"`, "unknown field"},
		{"missing previous", `"previous": {`, `"previousX": {`, "unknown field"},
		{"second value", "", "", "more than one JSON value"},
	} {
		in := valid
		if tc.from != "" {
			if !strings.Contains(in, tc.from) {
				t.Fatalf("%s: fixture has no %q", tc.name, tc.from)
			}
			in = strings.Replace(in, tc.from, tc.to, 1)
		} else {
			in += "{}"
		}
		if _, err := Parse([]byte(in)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error %v, want one naming %q", tc.name, err, tc.want)
		}
	}
	if _, err := Parse(bytes.Repeat([]byte(" "), MaxSize+1)); err == nil {
		t.Error("oversized manifest accepted")
	}
}

// TestSchemaMatchesParser: the schema's required fields and patterns are
// the ones Parse checks.
func TestSchemaMatchesParser(t *testing.T) {
	b, err := os.ReadFile("../../../api/release/release-manifest.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Required []string `json:"required"`
		Defs     map[string]struct {
			Pattern string `json:"pattern"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	if strings.Join(s.Required, ",") != strings.Join(required, ",") {
		t.Errorf("schema requires %v, Parse %v", s.Required, required)
	}
	for name, re := range map[string]string{
		"releaseVersion": releaseVersion.String(), "apiVersion": apiVersion.String(), "traefikTag": traefikTag.String(),
		"commit": commit.String(), "sha256": sha256Hex.String(), "digest": digest.String(), "fileName": fileName.String(),
	} {
		if s.Defs[name].Pattern != re {
			t.Errorf("$defs/%s pattern %q, Parse uses %q", name, s.Defs[name].Pattern, re)
		}
	}
}
