package releases

import (
	"strings"
	"time"

	"golang.org/x/mod/semver"
)

// Failure codes of the last check. Each says why the last check did not
// replace the status; the last good result is kept.
const (
	// FailureUnavailable: a source could not be reached or answered
	// with an unexpected status.
	FailureUnavailable = "unavailable"
	// FailureRateLimited: GitHub's rate limit was reached; RetryAt says
	// when the next check may run.
	FailureRateLimited = "rate_limited"
	// FailureInvalid: an answer was not valid release metadata.
	FailureInvalid = "invalid_metadata"
	// FailureRedirect: a download redirected somewhere it may not.
	FailureRedirect = "redirect_refused"
	// FailureTooLarge: an answer was larger than MaxBodyBytes.
	FailureTooLarge = "too_large"
)

// AgentVersion is what an agent last reported about itself. Version and
// APIVersion are empty when it has reported nothing.
type AgentVersion struct {
	ID         string
	Name       string
	Version    string
	APIVersion string
}

// AgentStatus is an agent's version with how it compares to the latest
// release. A comparison is nil when it is not known: no good release yet,
// or a version that is not a release version (such as dev).
type AgentStatus struct {
	AgentVersion
	BelowMinimumSafe *bool
	UpdateAvailable  *bool
}

// Installed is what runs here.
type Installed struct {
	// Dashboard is the release this build embedded.
	Dashboard string
	Agents    []AgentStatus
}

// ImageRef is a promoted image of a release: its index digest and the
// repositories it was pushed to.
type ImageRef struct {
	Digest       string
	Repositories []string
}

// Release is the latest published release, read from its release.json.
// Every value is text to show: nothing here is ever run or fetched.
type Release struct {
	Version     string
	APIVersion  string
	PublishedAt time.Time // zero when GitHub gave none
	// URL is the release's page, built from the tag, never taken from
	// an answer.
	URL         string
	MinimumSafe MinimumSafe
	// TraefikTested is the Traefik tag the release was tested with.
	TraefikTested string
	Dashboard     ImageRef
	Agent         ImageRef
	Compatibility string
}

// Safety says, per component, whether the installed release is older
// than the oldest one without a known security problem. Nil is unknown.
type Safety struct {
	Dashboard *bool
}

// Status is the update checker's state.
type Status struct {
	// Disabled is true when update checks are turned off; nothing is
	// ever fetched then.
	Disabled bool
	// Checking is true while a check runs.
	Checking  bool
	Installed Installed
	// Latest is the last release read successfully; nil before the first.
	Latest *Release
	// UpstreamTraefik is the latest Traefik release, shown on its own:
	// upgrading Traefik is not part of this project's releases.
	UpstreamTraefik  string
	BelowMinimumSafe Safety
	// UpdateAvailable says whether Latest is newer than the dashboard.
	UpdateAvailable *bool
	LastAttempt     time.Time // zero before the first check
	LastSuccess     time.Time // zero before the first good check
	// Failure is why the last check failed; empty when it succeeded.
	Failure string
	// RetryAt is when a refresh is accepted again; zero when it is now.
	RetryAt time.Time
	// Stale is true when LastSuccess is older than Interval plus an
	// hour, or there is none.
	Stale bool
}

// canonical returns v with a leading v, or "" when it is not a full
// release version (major.minor.patch, with an optional pre-release).
func canonical(v string) string {
	if v == "" {
		return ""
	}
	if !strings.HasPrefix(v, "v") {
		v = "v" + v
	}
	if !releaseVersion.MatchString(v) || !semver.IsValid(v) {
		return ""
	}
	return v
}

// older reports whether installed is older than want by semantic
// versioning precedence, or nil when either is not a release version.
func older(installed, want string) *bool {
	a, b := canonical(installed), canonical(want)
	if a == "" || b == "" {
		return nil
	}
	o := semver.Compare(a, b) < 0
	return &o
}
