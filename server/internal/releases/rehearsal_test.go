package releases

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestRehearsalRelease reads a release made by the release rehearsal
// (tests/release/rehearse.sh, case R14) through a local stand-in for GitHub
// and checks what the update checker shows for a v3.1.1 install. It runs
// only when TLD_REHEARSAL_RELEASE_DIR names a folder holding the
// rehearsal's release.json, github-release.json (the release as GitHub's
// API shows it) and traefik-latest.json; it writes status.json there.
func TestRehearsalRelease(t *testing.T) {
	dir := os.Getenv("TLD_REHEARSAL_RELEASE_DIR")
	if dir == "" {
		t.Skip("TLD_REHEARSAL_RELEASE_DIR is not set; run tests/release/rehearse.sh R14")
	}
	read := func(name string) []byte {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	manifestJSON, ghJSON, traefikJSON := read("release.json"), read("github-release.json"), read("traefik-latest.json")
	var gh struct {
		Tag string `json:"tag_name"`
	}
	if err := json.Unmarshal(ghJSON, &gh); err != nil {
		t.Fatal(err)
	}

	// The local endpoint answers the three addresses the checker builds.
	var asked []string
	mux := http.NewServeMux()
	serve := func(path string, body []byte) {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			asked = append(asked, r.URL.Path)
			if r.Header.Get("User-Agent") != UserAgent || r.URL.RawQuery != "" || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
				t.Errorf("%s was asked with more than the User-Agent: %v %q", r.URL.Path, r.Header, r.URL.RawQuery)
			}
			_, _ = w.Write(body)
		})
	}
	serve("/repos/"+Repository+"/releases/latest", ghJSON)
	serve("/"+Repository+"/releases/download/"+gh.Tag+"/release.json", manifestJSON)
	serve("/repos/"+UpstreamTraefik+"/releases/latest", traefikJSON)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	local, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	transport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != apiHost && req.URL.Host != downloadHost {
			t.Errorf("the checker asked %s", req.URL.Host)
		}
		r := req.Clone(req.Context())
		r.URL.Scheme, r.URL.Host = local.Scheme, local.Host
		return http.DefaultTransport.RoundTrip(r)
	})

	c := NewChecker(Options{
		Installed: "v3.1.1",
		Agents: func(context.Context) ([]AgentVersion, error) {
			return []AgentVersion{{ID: "a1", Name: "v3 agent", Version: "v3.1.1"}}, nil
		},
		Transport: transport,
		Now:       func() time.Time { return time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC) },
	})
	c.Check(context.Background())
	s := c.Status(context.Background())
	if s.Failure != "" || s.Latest == nil {
		t.Fatalf("the check failed: %q (asked %v)", s.Failure, asked)
	}

	m, err := Parse(manifestJSON)
	if err != nil {
		t.Fatal(err)
	}
	if s.Latest.Version != m.Version || s.Latest.Version != gh.Tag {
		t.Errorf("latest is %s; release.json says %s and GitHub %s", s.Latest.Version, m.Version, gh.Tag)
	}
	if s.Latest.Dashboard.Digest != m.Images.Dashboard.Digest || s.Latest.Agent.Digest != m.Images.Agent.Digest {
		t.Errorf("the checker shows digests %s and %s, release.json has %s and %s",
			s.Latest.Dashboard.Digest, s.Latest.Agent.Digest, m.Images.Dashboard.Digest, m.Images.Agent.Digest)
	}
	if s.UpdateAvailable == nil || !*s.UpdateAvailable {
		t.Errorf("a v3.1.1 dashboard is not told about %s", s.Latest.Version)
	}
	if len(s.Installed.Agents) != 1 || s.Installed.Agents[0].UpdateAvailable == nil || !*s.Installed.Agents[0].UpdateAvailable {
		t.Errorf("a v3.1.1 agent is not told about %s", s.Latest.Version)
	}
	if s.BelowMinimumSafe.Dashboard == nil || *s.BelowMinimumSafe.Dashboard {
		t.Errorf("v3.1.1 is shown as below the minimum safe %s", s.Latest.MinimumSafe.Dashboard)
	}
	if s.Latest.TraefikTested != m.Traefik.Tag || s.UpstreamTraefik == "" {
		t.Errorf("Traefik tested %q (want %q), upstream %q", s.Latest.TraefikTested, m.Traefik.Tag, s.UpstreamTraefik)
	}
	if len(asked) != 3 {
		t.Errorf("the checker made %d requests, want 3: %v", len(asked), asked)
	}
	out, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "status.json"), append(out, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
