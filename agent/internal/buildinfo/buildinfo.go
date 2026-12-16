// Package buildinfo holds the release, commit and build time the agent was
// built with. The release workflow sets them with -ldflags -X; a plain
// go build leaves the defaults.
package buildinfo

var (
	// Version is the release number without its leading v.
	Version = "dev"
	// Commit is the commit the binary was built from.
	Commit = "unknown"
	// BuildTime is when the binary was built, in RFC 3339.
	BuildTime = "unknown"
)
