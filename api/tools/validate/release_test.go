package validate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// TestReleaseManifestSchema checks api/release/release-manifest.schema.json
// against its fixtures: the valid and mismatched-versions manifests pass,
// the malformed one fails for its missing version and its bad digest. The
// Go parser (server/internal/releases) and the release script's validator
// (T26.1) are held to the same fixtures.
func TestReleaseManifestSchema(t *testing.T) {
	dir := filepath.Join(apiDir, "release")
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	c.UseRegexpEngine(ecmaRegexp)
	schema, err := c.Compile(filepath.Join(dir, "release-manifest.schema.json"))
	if err != nil {
		t.Fatalf("compile the schema: %v", err)
	}
	for name, wants := range map[string][]string{
		"valid":               nil,
		"mismatched-versions": nil,
		"malformed":           {"'version'", "/images/agent/digest"},
	} {
		f, err := os.Open(filepath.Join(dir, "fixtures", name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		v, err := jsonschema.UnmarshalJSON(f)
		_ = f.Close()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		err = schema.Validate(v)
		switch {
		case wants == nil && err != nil:
			t.Errorf("%s refused: %v", name, err)
		case wants != nil && err == nil:
			t.Errorf("%s accepted", name)
		case wants != nil:
			for _, want := range wants {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("%s: error does not name %s:\n%v", name, want, err)
				}
			}
		}
	}
}
