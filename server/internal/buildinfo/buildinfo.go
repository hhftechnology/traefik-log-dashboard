// Package buildinfo holds the version and source revision the dashboard was built
// from. The release build sets them with
//
//	-ldflags "-X <module>/internal/buildinfo.version=$VERSION -X <module>/internal/buildinfo.revision=$REVISION"
//
// and a plain go build keeps the defaults: version dev and no revision.
// Nothing about the build host or the build time is embedded, so two builds
// of one commit match.
package buildinfo

import (
	"fmt"
	"runtime"
	"runtime/debug"
)

// APIVersion is the version of the v1 HTTP contract this server
// serves, the contract's info.version in api/openapi.yaml (a test keeps
// them equal). It changes with the contract, never with the release.
const APIVersion = "1.0.0-draft"

// Set at link time; see the package comment.
var (
	version  = "dev"
	revision = ""
)

// Info is what a build reports about itself. It holds no setting, path,
// address or credential, so it may be shown to anyone.
type Info struct {
	// Version is the release, as tagged: v4.0.0, or dev for a local build.
	Version string `json:"version"`
	// Revision is the full commit the build came from; empty when unknown.
	Revision string `json:"revision"`
	// APIVersion is the API version, separate from the release version.
	APIVersion string `json:"apiVersion"`
	// GoVersion is the Go toolchain that built the binary.
	GoVersion string `json:"goVersion"`
}

// Get returns the build's Info.
func Get() Info {
	goVersion := runtime.Version()
	if bi, ok := debug.ReadBuildInfo(); ok && bi.GoVersion != "" {
		goVersion = bi.GoVersion
	}
	return Info{Version: version, Revision: revision, APIVersion: APIVersion, GoVersion: goVersion}
}

// String is the one-line form the version commands print, which starts
// with the version so that a script can compare it with a tag:
// "v4.0.0 (revision 0123abc..., API 1.0.0, go1.27.5)".
func (i Info) String() string {
	rev := i.Revision
	if rev == "" {
		rev = "unknown"
	}
	return fmt.Sprintf("%s (revision %s, API %s, %s)", i.Version, rev, i.APIVersion, i.GoVersion)
}
