package agents

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/config"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

func ids(as []store.EnvAgent) []string {
	out := make([]string, 0, len(as))
	for _, a := range as {
		out = append(out, a.ID)
	}
	return out
}

func parse(t *testing.T, env ...string) Env {
	t.Helper()
	e, err := ParseEnv(env, config.AgentSettings{})
	if err != nil {
		t.Fatalf("ParseEnv(%v) = %v", env, err)
	}
	return e
}

// failsNaming checks that ParseEnv refuses env with an error that names
// the variable and never shows a token.
func failsNaming(t *testing.T, name string, env ...string) {
	t.Helper()
	_, err := ParseEnv(env, config.AgentSettings{})
	var fe *config.FieldError
	if err == nil || !errors.As(err, &fe) || !strings.Contains(err.Error(), name) {
		t.Fatalf("ParseEnv(%v) = %v, want an error naming %s", env, err, name)
	}
	if strings.Contains(err.Error(), "s3cret") {
		t.Fatalf("error shows a token: %v", err)
	}
}

// v3 characterization, kept as v4 behavior where v4 does not differ.
func TestCharacterizationV3Parsing(t *testing.T) {
	for _, c := range []struct {
		name string
		env  []string
		want []string
	}{
		{"nothing", nil, nil},
		{"indexed sorted by number", []string{"AGENT_10_URL=http://ten:5000", "AGENT_2_URL=http://two:5000"}, []string{"agent-env-2", "agent-env-10"}},
		{"indexed explicit id prefixed", []string{"AGENT_1_URL=http://a:5000", "AGENT_1_ID=Edge Box"}, []string{"agent-env-edge-box"}},
		{"indexed explicit id kept", []string{"AGENT_1_URL=http://a:5000", "AGENT_1_ID=agent-env-edge"}, []string{"agent-env-edge"}},
		{"json", []string{`DASHBOARD_AGENTS_JSON=[{"url":"http://a:5000"},{"url":"http://b:5000","id":"b"}]`}, []string{"agent-env-json-1", "agent-env-b"}},
		{"json old name", []string{`DASHBOARD_AGENTS=[{"url":"http://a:5000"}]`}, []string{"agent-env-json-1"}},
		{"legacy", []string{"AGENT_API_URL=http://a:5000", "AGENT_API_TOKEN=s3cret"}, []string{"agent-env-default"}},
		{"legacy old names", []string{"AGENT_URL=http://a:5000"}, []string{"agent-env-default"}},
		{"indexed wins over json and legacy", []string{"AGENT_1_URL=http://a:5000", `DASHBOARD_AGENTS_JSON=[{"url":"http://b:5000"}]`, "AGENT_API_URL=http://c:5000"}, []string{"agent-env-1"}},
		{"json wins over legacy", []string{`DASHBOARD_AGENTS_JSON=[{"url":"http://b:5000"}]`, "AGENT_API_URL=http://c:5000"}, []string{"agent-env-json-1"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := ids(parse(t, c.env...).Agents); !slices.Equal(got, c.want) {
				t.Fatalf("ids = %v, want %v", got, c.want)
			}
		})
	}
}

func TestIndexedFields(t *testing.T) {
	e := parse(t, "AGENT_3_URL=http://edge:5000/", "AGENT_3_NAME=Edge", "AGENT_3_TOKEN=s3cret",
		"AGENT_3_LOCATION=off-site", "AGENT_3_DESCRIPTION=  rack 2 ", "AGENT_3_TAGS=a, b,,c")
	want := store.EnvAgent{ID: "agent-env-3", Name: "Edge", URL: "http://edge:5000", Token: "s3cret",
		Location: "off-site", Description: "rack 2", Tags: []string{"a", "b", "c"}}
	if len(e.Agents) != 1 || !equal(e.Agents[0], want) {
		t.Fatalf("agents = %+v, want %+v", e.Agents, want)
	}
	if e.Source != "AGENT_<n>_URL" {
		t.Fatalf("source = %q", e.Source)
	}
	if d := parse(t, "AGENT_1_URL=http://a:5000").Agents[0]; d.Name != "Agent 1" || d.Location != "on-site" {
		t.Fatalf("defaults = %+v", d)
	}
}

func TestJSONFields(t *testing.T) {
	e := parse(t, `DASHBOARD_AGENTS_JSON=[{"url":"https://a.example:8443","name":"A","token":"s3cret","location":"off-site","description":"d","tags":["x","",
"y"]},{"url":"http://b:5000","tags":"p, q"}]`)
	if len(e.Agents) != 2 || e.Agents[0].Name != "A" || e.Agents[0].Token != "s3cret" || !slices.Equal(e.Agents[0].Tags, []string{"x", "y"}) ||
		e.Agents[1].Name != "Env Agent 2" || !slices.Equal(e.Agents[1].Tags, []string{"p", "q"}) {
		t.Fatalf("agents = %+v", e.Agents)
	}
}

func TestTokenOnlyLegacyEnvRejected(t *testing.T) {
	// v3 made agent-env-default with an empty URL here.
	failsNaming(t, "AGENT_API_TOKEN", "AGENT_API_TOKEN=s3cret")
	failsNaming(t, "AGENT_TOKEN", "AGENT_TOKEN=s3cret")
	failsNaming(t, "AGENT_2_TOKEN", "AGENT_1_URL=http://a:5000", "AGENT_2_TOKEN=s3cret")
}

func TestMalformedAgentsJSONFailsStart(t *testing.T) {
	failsNaming(t, "DASHBOARD_AGENTS_JSON", `DASHBOARD_AGENTS_JSON=[{"url":`)
	failsNaming(t, "DASHBOARD_AGENTS_JSON", `DASHBOARD_AGENTS_JSON={"url":"http://a:5000"}`)
	failsNaming(t, "DASHBOARD_AGENTS_JSON", `DASHBOARD_AGENTS_JSON=[{"name":"no url","token":"s3cret"}]`)
	failsNaming(t, "DASHBOARD_AGENTS_JSON", `DASHBOARD_AGENTS_JSON=[{"url":"http://a:5000","location":"moon"}]`)
	failsNaming(t, "DASHBOARD_AGENTS", `DASHBOARD_AGENTS=[1]`)
}

func TestInvalidAgentConfigFailsStart(t *testing.T) {
	failsNaming(t, "AGENT_1_URL", "AGENT_1_URL=ftp://a")
	failsNaming(t, "AGENT_1_URL", "AGENT_1_URL=http://user:s3cret@a:5000")
	failsNaming(t, "AGENT_1_URL", "AGENT_1_URL=http:///nohost")
	failsNaming(t, "AGENT_1_LOCATION", "AGENT_1_URL=http://a:5000", "AGENT_1_LOCATION=moon")
	failsNaming(t, "AGENT_API_URL", "AGENT_API_URL=http://a:5000?token=s3cret")
	failsNaming(t, "AGENT_2_ID", "AGENT_1_URL=http://a:5000", "AGENT_1_ID=edge", "AGENT_2_URL=http://b:5000", "AGENT_2_ID=edge")
	failsNaming(t, "AGENT_1_ID", "AGENT_1_URL=http://a:5000", "AGENT_1_ID="+strings.Repeat("x", 60))
}

func TestStreamAgentJoinsRegistry(t *testing.T) {
	stream := config.AgentSettings{ID: "agent-1", URL: "http://stream:5000", Token: "s3cret"}
	e, err := ParseEnv([]string{"AGENT_1_URL=http://a:5000"}, stream)
	if err != nil || !slices.Equal(ids(e.Agents), []string{"agent-env-1", "agent-1"}) || e.Agents[1].Token != "s3cret" {
		t.Fatalf("agents = %+v, err %v", e.Agents, err)
	}
	stream.ID = "agent-env-1"
	if _, err := ParseEnv([]string{"AGENT_1_URL=http://a:5000"}, stream); err == nil || !strings.Contains(err.Error(), "DASHBOARD_AGENT_ID") {
		t.Fatalf("clash with stream agent = %v", err)
	}
}

func TestStrayIndexedFieldsWarn(t *testing.T) {
	e := parse(t, "AGENT_4_NAME=orphan")
	if len(e.Agents) != 0 || len(e.Warnings) != 1 || !strings.Contains(e.Warnings[0], "AGENT_4_NAME") {
		t.Fatalf("env = %+v", e)
	}
}

// Two agents with one URL are both read, so their requests count twice.
func TestSharedURLWarns(t *testing.T) {
	stream := config.AgentSettings{ID: "agent-1", URL: "http://a:5000/"}
	e, err := ParseEnv([]string{"AGENT_1_URL=http://a:5000", "AGENT_2_URL=http://b:5000"}, stream)
	if err != nil || len(e.Agents) != 3 || len(e.Warnings) != 1 ||
		!strings.Contains(e.Warnings[0], "agent-env-1 and agent-1 have the same URL") {
		t.Fatalf("env = %+v, %v", e, err)
	}
}

func equal(a, b store.EnvAgent) bool {
	return a.ID == b.ID && a.Name == b.Name && a.URL == b.URL && a.Token == b.Token && a.Location == b.Location &&
		a.Description == b.Description && slices.Equal(a.Tags, b.Tags)
}
