// Package agents builds the dashboard's agent registry from the
// environment and keeps the store's environment agents in step with it.
//
// Only an environment variable or a user's action ever defines an agent:
// with nothing configured the registry is empty, and no default agent is
// made up. Agents a user added through the API are never changed or
// removed here.
package agents

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/config"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// Env is the agents the environment defines, in order.
type Env struct {
	// Agents hold tokens: pass them to the store and never log them.
	Agents []store.EnvAgent
	// Source names the family the agents came from, for the start log:
	// AGENT_<n>_URL, DASHBOARD_AGENTS_JSON, AGENT_API_URL or empty.
	Source string
	// Warnings are settings that were read but define no agent.
	Warnings []string
}

// IDPrefix starts the ID of every agent from the v3 variable families.
const IDPrefix = "agent-env-"

var (
	indexedKey = regexp.MustCompile(`^AGENT_([0-9]+)_(URL|NAME|ID|TOKEN|LOCATION|DESCRIPTION|TAGS)$`)
	idUnsafe   = regexp.MustCompile(`[^a-z0-9_-]`)
	dashes     = regexp.MustCompile(`-+`)
)

// ParseEnv reads the v3 agent variables from environ (NAME=value lines,
// as os.Environ returns them), plus the agent the dashboard streams from
// when stream is configured. The families are used in v3's order, and
// only the first one that is set: AGENT_<n>_URL, then
// DASHBOARD_AGENTS_JSON (or DASHBOARD_AGENTS), then AGENT_API_URL (or
// AGENT_URL). The stream agent is added to whichever family is used.
//
// Unlike v3, a setting that can't be used is an error that names the
// variable, so the start stops: malformed JSON, a token without a URL, a
// bad URL or location, or an ID used twice. Errors never show a token.
func ParseEnv(environ []string, stream config.AgentSettings) (Env, error) {
	p := &parser{env: map[string]string{}}
	for _, kv := range environ {
		if k, v, ok := strings.Cut(kv, "="); ok && strings.TrimSpace(v) != "" {
			p.env[k] = strings.TrimSpace(v)
		}
	}
	e := p.indexed()
	if len(e.Agents) == 0 && len(p.errs) == 0 {
		e = p.json()
	}
	if len(e.Agents) == 0 && len(p.errs) == 0 {
		e = p.legacy()
	}
	e.Warnings = append(e.Warnings, p.warnings...)
	if stream.Configured() {
		e.Agents = append(e.Agents, store.EnvAgent{ID: stream.ID, Name: stream.ID, URL: stream.URL, Token: stream.Token})
		p.from = append(p.from, "DASHBOARD_AGENT_ID")
		if e.Source == "" {
			e.Source = "DASHBOARD_AGENT_URL"
		}
	}
	p.unique(e.Agents)
	e.Warnings = append(e.Warnings, sharedURLs(e.Agents)...)
	if err := p.err(); err != nil {
		return Env{}, err
	}
	return e, nil
}

type parser struct {
	env      map[string]string
	errs     []error
	warnings []string
	// from names, for each agent parsed so far, the variable its ID came
	// from, so a duplicate is reported against it.
	from []string
}

func (p *parser) fail(name, value, format string, args ...any) {
	p.errs = append(p.errs, &config.FieldError{Name: name, Value: value, Reason: fmt.Sprintf(format, args...)})
}

func (p *parser) err() error {
	if len(p.errs) == 0 {
		return nil
	}
	return fmt.Errorf("invalid agent configuration: %w", errors.Join(p.errs...))
}

func (p *parser) indexed() Env {
	fields := map[int][]string{}
	for k := range p.env {
		if m := indexedKey.FindStringSubmatch(k); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
				fields[n] = append(fields[n], k)
			}
		}
	}
	var e Env
	for _, n := range slices.Sorted(maps.Keys(fields)) {
		pre := fmt.Sprintf("AGENT_%d_", n)
		raw, ok := p.env[pre+"URL"]
		if !ok {
			if _, has := p.env[pre+"TOKEN"]; has {
				p.fail(pre+"TOKEN", "[redacted]", "set %sURL too", pre)
				continue
			}
			names := fields[n]
			slices.Sort(names)
			p.warnings = append(p.warnings, fmt.Sprintf("%s ignored: %sURL is not set", strings.Join(names, ", "), pre))
			continue
		}
		a := store.EnvAgent{
			ID:          p.id(pre+"ID", p.env[pre+"ID"], fmt.Sprintf("%s%d", IDPrefix, n)),
			Name:        orDefault(p.env[pre+"NAME"], fmt.Sprintf("Agent %d", n)),
			URL:         p.url(pre+"URL", raw),
			Token:       p.env[pre+"TOKEN"],
			Location:    p.location(pre+"LOCATION", p.env[pre+"LOCATION"]),
			Description: p.env[pre+"DESCRIPTION"],
			Tags:        splitTags(p.env[pre+"TAGS"]),
		}
		e.Agents = append(e.Agents, a)
		p.from = append(p.from, idVar(pre+"ID", pre+"URL", p.env))
	}
	if len(e.Agents) > 0 {
		e.Source = "AGENT_<n>_URL"
	}
	return e
}

type jsonAgent struct {
	ID          *string         `json:"id"`
	Name        *string         `json:"name"`
	URL         *string         `json:"url"`
	Token       *string         `json:"token"`
	Location    *string         `json:"location"`
	Description *string         `json:"description"`
	Tags        json.RawMessage `json:"tags"`
}

func (p *parser) json() Env {
	name := "DASHBOARD_AGENTS_JSON"
	raw, ok := p.env[name]
	if !ok {
		name = "DASHBOARD_AGENTS"
		if raw, ok = p.env[name]; !ok {
			return Env{}
		}
	}
	var list []jsonAgent
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		// The value can hold tokens, so only the parser's message is shown.
		p.fail(name, "[redacted]", "want a JSON array of agents such as [{\"url\":\"http://agent:5000\"}]: %s", jsonReason(err))
		return Env{}
	}
	var e Env
	for i, j := range list {
		at := fmt.Sprintf("%s[%d]", name, i)
		if j.URL == nil || strings.TrimSpace(*j.URL) == "" {
			p.fail(at, "[redacted]", "url is required")
			continue
		}
		n := i + 1
		tags, err := jsonTags(j.Tags)
		if err != nil {
			p.fail(at+".tags", "[redacted]", "want a list of strings or one comma-separated string")
		}
		e.Agents = append(e.Agents, store.EnvAgent{
			ID:          p.id(at+".id", str(j.ID), fmt.Sprintf("%sjson-%d", IDPrefix, n)),
			Name:        orDefault(str(j.Name), fmt.Sprintf("Env Agent %d", n)),
			URL:         p.url(at+".url", strings.TrimSpace(*j.URL)),
			Token:       str(j.Token),
			Location:    p.location(at+".location", str(j.Location)),
			Description: str(j.Description),
			Tags:        tags,
		})
		p.from = append(p.from, at+".id")
	}
	if len(e.Agents) > 0 {
		e.Source = name
	}
	return e
}

func (p *parser) legacy() Env {
	urlVar, raw := first(p.env, "AGENT_API_URL", "AGENT_URL")
	tokenVar, token := first(p.env, "AGENT_API_TOKEN", "AGENT_TOKEN")
	if urlVar == "" {
		if tokenVar != "" {
			p.fail(tokenVar, "[redacted]", "set AGENT_API_URL too")
		}
		return Env{}
	}
	a := store.EnvAgent{
		ID:          IDPrefix + "default",
		Name:        orDefault(p.env["AGENT_NAME"], "Default Agent"),
		URL:         p.url(urlVar, raw),
		Token:       token,
		Location:    p.location("AGENT_LOCATION", p.env["AGENT_LOCATION"]),
		Description: p.env["AGENT_DESCRIPTION"],
		Tags:        splitTags(p.env["AGENT_TAGS"]),
	}
	p.from = append(p.from, urlVar)
	return Env{Agents: []store.EnvAgent{a}, Source: "AGENT_API_URL"}
}

// id normalizes an explicit ID as v3 did: lower case, other characters
// turned into dashes, and the agent-env- prefix added when missing.
func (p *parser) id(name, raw, fallback string) string {
	id := strings.ToLower(strings.TrimSpace(raw))
	id = strings.Trim(dashes.ReplaceAllString(idUnsafe.ReplaceAllString(id, "-"), "-"), "-")
	if id == "" {
		return fallback
	}
	if !strings.HasPrefix(id, IDPrefix) {
		id = IDPrefix + id
	}
	if len(id) > 64 {
		p.fail(name, raw, "the ID with its %s prefix is longer than 64 characters", IDPrefix)
	}
	return id
}

// url accepts an http or https URL with a host and no user information,
// query or fragment, so a credential can only travel in the token, and
// drops trailing slashes as v3 did.
func (p *parser) url(name, raw string) string {
	out, err := NormalizeURL(raw)
	if err != nil {
		shown := raw
		if errors.Is(err, errURLSecret) {
			shown = "[redacted]"
		}
		p.fail(name, shown, "want an http or https URL with a host and no user, query or fragment, such as http://agent:5000")
		return raw
	}
	return out
}

// errURLSecret marks a refused URL that may hold a credential, so it is
// never shown back.
var errURLSecret = errors.New("agent URL may hold a credential")

// errURLShape marks any other refused URL.
var errURLShape = errors.New("agent URL is not an http or https URL with a host")

// NormalizeURL accepts an agent URL the way the environment and the API
// both do: http or https with a host, and no user information, query or
// fragment, so a credential can only travel in the token. Trailing slashes
// are dropped, as v3 did.
func NormalizeURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	switch {
	case err != nil, u.User != nil, u.RawQuery != "", u.ForceQuery, u.Fragment != "":
		return "", errURLSecret
	case u.Scheme != "http" && u.Scheme != "https", u.Host == "", u.Hostname() == "",
		strings.ContainsAny(raw, " \t\r\n"):
		return "", errURLShape
	}
	return strings.TrimRight(raw, "/"), nil
}

func (p *parser) location(name, raw string) string {
	switch raw {
	case "", "on-site":
		return "on-site"
	case "off-site":
		return raw
	}
	p.fail(name, raw, "want on-site or off-site")
	return raw
}

// unique reports an ID used by two agents against the second one's
// variable.
func (p *parser) unique(as []store.EnvAgent) {
	seen := map[string]bool{}
	for i, a := range as {
		if seen[a.ID] {
			p.fail(p.from[i], a.ID, "agent ID %s is already used by another configured agent", a.ID)
		}
		seen[a.ID] = true
	}
}

// sharedURLs warns of agents with one URL: each is ingested, so views of
// both count every request twice.
func sharedURLs(as []store.EnvAgent) []string {
	var out []string
	first := map[string]string{}
	for _, a := range as {
		u := strings.TrimRight(a.URL, "/")
		if id, ok := first[u]; ok {
			out = append(out, fmt.Sprintf("agents %s and %s have the same URL, so their requests are counted twice; remove one of them", id, a.ID))
			continue
		}
		first[u] = a.ID
	}
	return out
}

func idVar(idName, urlName string, env map[string]string) string {
	if _, ok := env[idName]; ok {
		return idName
	}
	return urlName
}

func first(env map[string]string, names ...string) (string, string) {
	for _, n := range names {
		if v, ok := env[n]; ok {
			return n, v
		}
	}
	return "", ""
}

func orDefault(v, def string) string {
	if v = strings.TrimSpace(v); v == "" {
		return def
	}
	return v
}

func str(v *string) string {
	if v == nil {
		return ""
	}
	return strings.TrimSpace(*v)
}

func splitTags(raw string) []string {
	var tags []string
	for t := range strings.SplitSeq(raw, ",") {
		if t = strings.TrimSpace(t); t != "" {
			tags = append(tags, t)
		}
	}
	return tags
}

func jsonTags(raw json.RawMessage) ([]string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return splitTags(s), nil
	}
	var list []string
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, err
	}
	var tags []string
	for _, t := range list {
		if t = strings.TrimSpace(t); t != "" {
			tags = append(tags, t)
		}
	}
	return tags, nil
}

// jsonReason keeps the decoder's message without the input it quotes.
func jsonReason(err error) string {
	var se *json.SyntaxError
	var te *json.UnmarshalTypeError
	switch {
	case errors.As(err, &se):
		return fmt.Sprintf("syntax error at byte %d", se.Offset)
	case errors.As(err, &te):
		return fmt.Sprintf("a %s where %s was expected", te.Value, te.Type)
	}
	return "it is not valid JSON"
}
