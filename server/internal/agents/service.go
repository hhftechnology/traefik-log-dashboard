package agents

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// Limits of the v1 contract for an agent registration.
const (
	MaxNameLength        = 256
	MaxURLLength         = 2048
	MaxTokenLength       = 4096
	MaxDescriptionLength = 1024
	MaxImport            = 500
)

// ErrEnvOnly means agents are managed only by environment variables
// (DASHBOARD_AGENTS_ENV_ONLY), so no user may change them.
var ErrEnvOnly = errors.New("agents: agents are managed only by environment variables")

// FieldError is an input the contract does not accept. It wraps
// store.ErrInvalid and never holds the value, which can be a token.
type FieldError struct {
	Field  string
	Reason string
}

func (e *FieldError) Error() string { return "agents: " + e.Field + ": " + e.Reason }
func (e *FieldError) Unwrap() error { return store.ErrInvalid }

func fieldError(field, reason string) error { return &FieldError{Field: field, Reason: reason} }

// Service registers, changes and removes agents for the v1 API. Agents
// defined in the environment are listed but never changed here, and no
// result ever holds a token: store.Agent only says whether one is stored.
type Service struct {
	Agents    store.Agents
	Selection store.Selection
	// EnvOnly refuses every change with ErrEnvOnly.
	EnvOnly bool
	// Removed, when set, is told the ID of every agent a call deleted, so
	// its pipelines and open streams stop.
	Removed func(id string)
	// Changed, when set, is told after every call that may have added,
	// changed or removed an agent, such as the health checker's Notify.
	Changed func()
}

func (s *Service) changed() {
	if s.Changed != nil {
		s.Changed()
	}
}

// Input is a registration as the API sends it: create, and each import
// entry. Nil fields take the contract's default.
type Input struct {
	Name        string
	URL         string
	Token       *string
	Enabled     *bool
	Description *string
}

// Change is an update. A field that is not set keeps its value. Token and
// Description are set with a nil value to remove them.
type Change struct {
	Name           *string
	URL            *string
	SetToken       bool
	Token          *string
	Enabled        *bool
	SetDescription bool
	Description    *string
}

// List returns every agent, environment ones included, ordered by number.
func (s *Service) List(ctx context.Context) ([]store.Agent, error) { return s.Agents.List(ctx) }

// Get returns one agent.
func (s *Service) Get(ctx context.Context, id string) (store.Agent, error) {
	return s.Agents.Get(ctx, id)
}

// Create registers a user agent. Its URL may not be one another agent
// already has (store.ErrConflict).
func (s *Service) Create(ctx context.Context, in Input) (store.Agent, error) {
	if s.EnvOnly {
		return store.Agent{}, ErrEnvOnly
	}
	na, err := newAgent(in)
	if err != nil {
		return store.Agent{}, err
	}
	na.UniqueURL = true
	a, err := s.Agents.Create(ctx, na)
	if err == nil {
		s.changed()
	}
	return a, err
}

// Update changes a user agent. An environment agent is store.ErrImmutable.
func (s *Service) Update(ctx context.Context, id string, c Change) (store.Agent, error) {
	if s.EnvOnly {
		return store.Agent{}, ErrEnvOnly
	}
	var p store.AgentPatch
	if c.Name != nil {
		name, err := checkName(*c.Name)
		if err != nil {
			return store.Agent{}, err
		}
		p.Name = &name
	}
	if c.URL != nil {
		u, err := checkURL(*c.URL)
		if err != nil {
			return store.Agent{}, err
		}
		p.URL, p.ConfiguredURL, p.UniqueURL = &u, &u, true
	}
	if c.SetToken {
		token := ""
		if c.Token != nil {
			if err := checkToken(*c.Token); err != nil {
				return store.Agent{}, err
			}
			token = *c.Token
		}
		p.Token = &token
	}
	if c.SetDescription {
		d := ""
		if c.Description != nil {
			if err := checkDescription(*c.Description); err != nil {
				return store.Agent{}, err
			}
			d = *c.Description
		}
		p.Description = &d
	}
	p.Enabled = c.Enabled
	if !p.ChangesRegistration() {
		return store.Agent{}, fieldError("body", "changes nothing")
	}
	a, err := s.Agents.Update(ctx, id, p)
	if err == nil {
		s.changed()
	}
	return a, err
}

// Delete removes a user agent with its selections and grants.
func (s *Service) Delete(ctx context.Context, id string) error {
	if s.EnvOnly {
		return ErrEnvOnly
	}
	if err := s.Agents.Delete(ctx, id); err != nil {
		return err
	}
	s.removed(id)
	s.changed()
	return nil
}

func (s *Service) removed(id string) {
	if s.Removed != nil {
		s.Removed(id)
	}
}

// Bulk applies one action to each agent in one transaction and reports
// each result. With EnvOnly every agent fails with ErrEnvOnly and nothing
// is written.
func (s *Service) Bulk(ctx context.Context, action store.BulkAction, ids []string) ([]store.BulkOutcome, error) {
	if s.EnvOnly {
		if err := store.ValidateBulk(action, ids); err != nil {
			return nil, err
		}
		out := make([]store.BulkOutcome, len(ids))
		for i, id := range ids {
			out[i] = store.BulkOutcome{ID: id, Err: ErrEnvOnly}
		}
		return out, nil
	}
	out, err := s.Agents.Bulk(ctx, action, ids)
	if err != nil {
		return nil, err
	}
	s.changed()
	if action == store.BulkDelete {
		for _, o := range out {
			if o.Err == nil {
				s.removed(o.ID)
			}
		}
	}
	return out, nil
}

// Import registers entries in one transaction. An entry that is not valid
// fails alone with a FieldError; the rest is store.Agents.Import.
func (s *Service) Import(ctx context.Context, entries []Input, o store.ImportOptions) ([]store.ImportOutcome, error) {
	if s.EnvOnly {
		return nil, ErrEnvOnly
	}
	if len(entries) == 0 || len(entries) > MaxImport {
		return nil, fieldError("agents", fmt.Sprintf("an import holds 1 to %d agents", MaxImport))
	}
	out := make([]store.ImportOutcome, len(entries))
	var valid []store.NewAgent
	var at []int
	for i, e := range entries {
		out[i] = store.ImportOutcome{Index: i}
		na, err := newAgent(e)
		if err != nil {
			out[i].Err = err
			continue
		}
		valid = append(valid, na)
		at = append(at, i)
	}
	if len(valid) > 0 {
		res, err := s.Agents.Import(ctx, valid, o)
		if err != nil {
			return nil, err
		}
		if !o.DryRun {
			s.changed()
		}
		for k, r := range res {
			r.Index = at[k]
			out[at[k]] = r
		}
	}
	return out, nil
}

// Export returns the agents users registered, ordered by number, without
// tokens. Environment agents are left out: the environment defines them.
func (s *Service) Export(ctx context.Context) ([]store.Agent, error) {
	list, err := s.Agents.List(ctx)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(list, func(a store.Agent) bool { return a.Source != store.SourceUser }), nil
}

// GetSelection returns the user's selection. A user who never set one
// gets ok false and an empty selection.
func (s *Service) GetSelection(ctx context.Context, userID string) (sel store.AgentSelection, ok bool, err error) {
	sel, err = s.Selection.Get(ctx, userID)
	if errors.Is(err, store.ErrNotFound) {
		return store.AgentSelection{AgentIDs: []string{}}, false, nil
	}
	return sel, err == nil, err
}

// SetSelection replaces the user's selection. An agent that does not
// exist is store.ErrNotFound.
func (s *Service) SetSelection(ctx context.Context, userID string, agentIDs []string) (store.AgentSelection, error) {
	return s.Selection.Set(ctx, userID, agentIDs)
}

func newAgent(in Input) (store.NewAgent, error) {
	name, err := checkName(in.Name)
	if err != nil {
		return store.NewAgent{}, err
	}
	u, err := checkURL(in.URL)
	if err != nil {
		return store.NewAgent{}, err
	}
	na := store.NewAgent{Name: name, URL: u, ConfiguredURL: u, Source: store.SourceUser}
	if in.Token != nil {
		if err := checkToken(*in.Token); err != nil {
			return store.NewAgent{}, err
		}
		na.Token = *in.Token
	}
	if in.Description != nil {
		if err := checkDescription(*in.Description); err != nil {
			return store.NewAgent{}, err
		}
		na.Description = *in.Description
	}
	if in.Enabled != nil {
		na.Disabled = !*in.Enabled
	}
	return na, nil
}

func checkName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > MaxNameLength {
		return "", fieldError("name", fmt.Sprintf("must be 1 to %d characters", MaxNameLength))
	}
	return name, nil
}

func checkURL(raw string) (string, error) {
	if len(raw) > MaxURLLength {
		return "", fieldError("url", fmt.Sprintf("must be at most %d characters", MaxURLLength))
	}
	u, err := NormalizeURL(strings.TrimSpace(raw))
	if err != nil {
		return "", fieldError("url", "must be an http or https URL with a host and no user, query or fragment")
	}
	return u, nil
}

func checkToken(token string) error {
	if token == "" || utf8.RuneCountInString(token) > MaxTokenLength {
		return fieldError("token", fmt.Sprintf("must be 1 to %d characters", MaxTokenLength))
	}
	return nil
}

func checkDescription(d string) error {
	if utf8.RuneCountInString(d) > MaxDescriptionLength {
		return fieldError("description", fmt.Sprintf("must be at most %d characters", MaxDescriptionLength))
	}
	return nil
}
