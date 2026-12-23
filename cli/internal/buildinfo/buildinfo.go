// Package buildinfo holds the release, commit and build time the CLI was
// built with. The release build sets them with -ldflags -X (see the
// Makefile); a plain go build leaves the defaults.
package buildinfo

var (
	// Version is the release number without its leading v.
	Version = "dev"
	// Commit is the commit the binary was built from.
	Commit = "unknown"
	// BuildTime is when the binary was built, in RFC 3339.
	BuildTime = "unknown"
)
