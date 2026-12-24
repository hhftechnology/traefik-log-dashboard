package agentclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// Agent routes the handshake reads.
const (
	// LivePath needs no token. An agent older than v4 answers 404.
	LivePath = "/api/v1/health/live"
	// StatusPath needs the token. It reports the agent's versions once the
	// agent has them; before that it may be missing or carry none.
	StatusPath = "/api/v1/status"
)

// SupportedAPIMajor is the agent API major this CLI speaks.
const SupportedAPIMajor = 1

// SupportedAPIRange names SupportedAPIMajor for messages.
var SupportedAPIRange = strconv.Itoa(SupportedAPIMajor) + ".x"

// IncompatibleError means the agent and this CLI can't work together.
type IncompatibleError struct{ msg string }

func (e *IncompatibleError) Error() string { return e.msg }

// HandshakeResult is what the agent reported.
type HandshakeResult struct {
	// Known is false when the agent did not report an API version.
	Known             bool
	AgentVersion      string
	AgentAPIVersion   string
	MinimumCLIVersion string
}

func (r HandshakeResult) String() string {
	if !r.Known {
		return "agent version unknown; the agent does not report it yet"
	}
	return fmt.Sprintf("agent %s, API %s (this CLI speaks API %s)", orUnknown(r.AgentVersion), r.AgentAPIVersion, SupportedAPIRange)
}

// Handshake checks that the agent is v4 or later, that its token is
// accepted and that its API version is one this CLI speaks. cliVersion is
// this CLI's release, checked against the agent's minimum CLI version when
// the agent reports one.
//
// It returns an *IncompatibleError or an error wrapping
// ErrCredentialRejected when the CLI must not start, and any other error
// when the agent could not be reached; the caller may start anyway and try
// again later.
func (c *Client) Handshake(ctx context.Context, cliVersion string) (HandshakeResult, error) {
	var res HandshakeResult
	if _, _, err := c.once(ctx, LivePath, nil, false); err != nil {
		var se *StatusError
		if errors.As(err, &se) && (se.Code == http.StatusNotFound || se.Code == http.StatusMethodNotAllowed) {
			return res, &IncompatibleError{fmt.Sprintf(
				"the agent at %s has no %s route; it runs a version older than v4, and this CLI needs a v4 agent (API %s)",
				c.base.Host, LivePath, SupportedAPIRange)}
		}
		return res, err
	}

	body, _, err := c.once(ctx, StatusPath, nil, true)
	if err != nil {
		var se *StatusError
		if errors.Is(err, ErrCredentialRejected) || !errors.As(err, &se) {
			return res, err
		}
		// No status route yet, or the token's scopes don't cover it: the
		// versions can't be read, so the CLI goes on without the check.
		return res, nil
	}
	var st struct {
		Version           string `json:"version"`
		APIVersion        string `json:"apiVersion"`
		MinimumCLIVersion string `json:"minimumCliVersion"`
	}
	if json.Unmarshal(body, &st) != nil || st.APIVersion == "" {
		return res, nil
	}
	res = HandshakeResult{Known: true, AgentVersion: st.Version, AgentAPIVersion: st.APIVersion, MinimumCLIVersion: st.MinimumCLIVersion}

	agentAPI, ok := parseVersion(st.APIVersion)
	if !ok || agentAPI.major != SupportedAPIMajor {
		return res, &IncompatibleError{fmt.Sprintf(
			"the agent at %s speaks API %s and this CLI speaks API %s; use a CLI and an agent from the same major release",
			c.base.Host, st.APIVersion, SupportedAPIRange)}
	}
	if st.MinimumCLIVersion != "" {
		minimum, okMin := parseVersion(st.MinimumCLIVersion)
		cli, okCLI := parseVersion(cliVersion)
		if okMin && okCLI && cli.less(minimum) {
			return res, &IncompatibleError{fmt.Sprintf(
				"the agent at %s needs CLI %s or later and this CLI is %s; update the CLI",
				c.base.Host, st.MinimumCLIVersion, cliVersion)}
		}
	}
	return res, nil
}

type version struct {
	major, minor, patch int
	pre                 string
}

// parseVersion reads MAJOR.MINOR.PATCH with an optional leading v and
// pre-release; build metadata is ignored. "dev" and other words fail.
func parseVersion(s string) (version, bool) {
	s, _, _ = strings.Cut(strings.TrimPrefix(s, "v"), "+")
	core, pre, _ := strings.Cut(s, "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return version{}, false
	}
	var n [3]int
	for i, p := range parts {
		v, err := strconv.Atoi(p)
		if err != nil || v < 0 {
			return version{}, false
		}
		n[i] = v
	}
	return version{n[0], n[1], n[2], pre}, true
}

// less orders versions; a pre-release comes before its release.
func (v version) less(o version) bool {
	switch {
	case v.major != o.major:
		return v.major < o.major
	case v.minor != o.minor:
		return v.minor < o.minor
	case v.patch != o.patch:
		return v.patch < o.patch
	case v.pre == o.pre:
		return false
	case v.pre == "" || o.pre == "":
		return v.pre != ""
	}
	return v.pre < o.pre
}

func orUnknown(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}
