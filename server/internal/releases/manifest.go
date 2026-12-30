// Package releases reads release manifests (release.json), the metadata a
// release publishes: its version, source and merge commits, promoted image
// digests, CLI file hashes, the Traefik image it was tested with and the
// minimum safe versions. The schema is api/release/release-manifest.schema.json;
// Parse checks the same rules, and tests hold both to the same fixtures.
//
// A manifest is data. Nothing in it is ever run, and its text is shown as
// text.
package releases

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
)

// SchemaVersion is the only schemaVersion Parse accepts.
const SchemaVersion = 1

// MaxSize bounds the manifest Parse reads.
const MaxSize = 1 << 20

// Manifest is a release.json.
type Manifest struct {
	SchemaVersion int         `json:"schemaVersion"`
	Version       string      `json:"version"`
	Revision      string      `json:"revision"`
	Merge         string      `json:"merge"`
	APIVersion    string      `json:"apiVersion"`
	Images        Images      `json:"images"`
	CLI           CLI         `json:"cli"`
	Traefik       Traefik     `json:"traefik"`
	MinimumSafe   MinimumSafe `json:"minimumSafe"`
	Compatibility string      `json:"compatibility"`
	// Previous is the release before this one; nil for the first.
	Previous *Previous `json:"previous"`
}

// Images are the promoted images.
type Images struct {
	Dashboard Image `json:"dashboard"`
	Agent     Image `json:"agent"`
}

// Image is one promoted multi-platform image.
type Image struct {
	Digest       string     `json:"digest"`
	Platforms    []Platform `json:"platforms"`
	Repositories []string   `json:"repositories"`
}

// Platform is one platform's manifest in an image index.
type Platform struct {
	Platform string `json:"platform"`
	Digest   string `json:"digest"`
}

// CLI holds the released CLI files.
type CLI struct {
	// Files maps each file name to its SHA-256 in hex.
	Files map[string]string `json:"files"`
}

// Traefik is the Traefik image the release was tested with.
type Traefik struct {
	Tag    string `json:"tag"`
	Digest string `json:"digest"`
}

// MinimumSafe holds the oldest release of each component without a known
// security problem.
type MinimumSafe struct {
	Dashboard string `json:"dashboard"`
	Agent     string `json:"agent"`
	CLI       string `json:"cli"`
}

// Previous is the release before this one.
type Previous struct {
	Tag    string         `json:"tag"`
	Images PreviousImages `json:"images"`
}

// PreviousImages are the index digests of the previous release.
type PreviousImages struct {
	Dashboard string `json:"dashboard"`
	Agent     string `json:"agent"`
}

// The schema's patterns ($defs in the schema file).
var (
	releaseVersion = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$`)
	apiVersion     = regexp.MustCompile(`^(0|[1-9][0-9]*)(\.(0|[1-9][0-9]*)){0,2}(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$`)
	traefikTag     = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$`)
	commit         = regexp.MustCompile(`^[0-9a-f]{40}$`)
	sha256Hex      = regexp.MustCompile(`^[0-9a-f]{64}$`)
	digest         = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	fileName       = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	repository     = regexp.MustCompile(`^[a-z0-9.-]+(:[0-9]+)?(/[a-z0-9._-]+)+$`)
	platforms      = map[string]bool{"linux/amd64": true, "linux/arm64": true, "linux/arm/v7": true}
)

// required lists the top-level fields every manifest has; previous is
// required too but may be null.
var required = []string{"schemaVersion", "version", "revision", "merge", "apiVersion", "images", "cli", "traefik", "minimumSafe", "compatibility", "previous"}

// Parse reads one manifest of at most MaxSize bytes and checks it against
// the schema's rules. Unknown fields, a missing field and a second JSON
// value are errors. The error lists every problem found, each naming the
// field by its JSON path.
func Parse(data []byte) (Manifest, error) {
	var m Manifest
	if len(data) > MaxSize {
		return m, fmt.Errorf("release manifest is larger than %d bytes", MaxSize)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return m, fmt.Errorf("release manifest: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return m, errors.New("release manifest: more than one JSON value")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return m, fmt.Errorf("release manifest is not a JSON object: %w", err)
	}
	var errs []error
	for _, k := range required {
		if _, ok := fields[k]; !ok {
			errs = append(errs, fmt.Errorf("/%s: missing", k))
		}
	}
	errs = append(errs, m.check()...)
	return m, errors.Join(errs...)
}

// check applies the schema's rules to the decoded values.
func (m Manifest) check() []error {
	var errs []error
	want := func(ok bool, path, format string, args ...any) {
		if !ok {
			errs = append(errs, fmt.Errorf("%s: "+format, append([]any{path}, args...)...))
		}
	}
	match := func(re *regexp.Regexp, max int, path, value string) {
		want(value != "", path, "missing")
		if value != "" {
			want(len(value) <= max && re.MatchString(value), path, "%q is not valid", value)
		}
	}
	want(m.SchemaVersion == SchemaVersion, "/schemaVersion", "%d is not %d", m.SchemaVersion, SchemaVersion)
	match(releaseVersion, 64, "/version", m.Version)
	match(commit, 40, "/revision", m.Revision)
	match(commit, 40, "/merge", m.Merge)
	match(apiVersion, 32, "/apiVersion", m.APIVersion)
	for name, img := range map[string]Image{"dashboard": m.Images.Dashboard, "agent": m.Images.Agent} {
		path := "/images/" + name
		match(digest, 71, path+"/digest", img.Digest)
		want(len(img.Platforms) >= 1 && len(img.Platforms) <= 8, path+"/platforms", "has %d entries, want 1 to 8", len(img.Platforms))
		for i, p := range img.Platforms {
			want(platforms[p.Platform], fmt.Sprintf("%s/platforms/%d/platform", path, i), "%q is not a released platform", p.Platform)
			match(digest, 71, fmt.Sprintf("%s/platforms/%d/digest", path, i), p.Digest)
		}
		want(len(img.Repositories) >= 1 && len(img.Repositories) <= 4, path+"/repositories", "has %d entries, want 1 to 4", len(img.Repositories))
		seen := map[string]bool{}
		for i, r := range img.Repositories {
			match(repository, 128, fmt.Sprintf("%s/repositories/%d", path, i), r)
			want(!seen[r], fmt.Sprintf("%s/repositories/%d", path, i), "%q is listed twice", r)
			seen[r] = true
		}
	}
	want(len(m.CLI.Files) >= 1 && len(m.CLI.Files) <= 64, "/cli/files", "has %d entries, want 1 to 64", len(m.CLI.Files))
	for name, sum := range m.CLI.Files {
		want(len(name) <= 128 && fileName.MatchString(name), "/cli/files", "file name %q is not valid", name)
		match(sha256Hex, 64, "/cli/files/"+name, sum)
	}
	match(traefikTag, 32, "/traefik/tag", m.Traefik.Tag)
	match(digest, 71, "/traefik/digest", m.Traefik.Digest)
	match(releaseVersion, 64, "/minimumSafe/dashboard", m.MinimumSafe.Dashboard)
	match(releaseVersion, 64, "/minimumSafe/agent", m.MinimumSafe.Agent)
	match(releaseVersion, 64, "/minimumSafe/cli", m.MinimumSafe.CLI)
	n := len([]rune(m.Compatibility))
	want(n >= 1 && n <= 4000, "/compatibility", "has %d characters, want 1 to 4000", n)
	if p := m.Previous; p != nil {
		match(releaseVersion, 64, "/previous/tag", p.Tag)
		match(digest, 71, "/previous/images/dashboard", p.Images.Dashboard)
		match(digest, 71, "/previous/images/agent", p.Images.Agent)
	}
	return errs
}
