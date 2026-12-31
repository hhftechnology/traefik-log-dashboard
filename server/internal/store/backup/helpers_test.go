package backup_test

import (
	"context"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/statedir"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/sqlite"
)

const userID = "usr_selection"

var settingKeys = []string{"ui", "retention"}

// newState prepares a v4 state directory at <data>/v4/dashboard, the
// default layout, and returns it with the data directory.
func newState(t *testing.T) (*statedir.State, string) {
	t.Helper()
	data := t.TempDir()
	return openState(t, data), data
}

func stateOptions(data string) statedir.Options {
	return statedir.Options{Dir: filepath.Join(data, "v4", "dashboard"), LegacyRoot: data}
}

func openState(t *testing.T, data string) *statedir.State {
	t.Helper()
	st, err := statedir.Open(context.Background(), stateOptions(data))
	if err != nil {
		t.Fatalf("statedir.Open: %v", err)
	}
	return st
}

func openSQLite(t *testing.T, st *statedir.State) *sqlite.Store {
	t.Helper()
	s, err := sqlite.Open(context.Background(), sqlite.Options{Dir: st.Dir, InstallID: st.Marker.InstallID})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	return s
}

func closeStore(t *testing.T, s store.Store) {
	t.Helper()
	if err := s.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
}

func must[T any](t *testing.T) func(T, error) T {
	t.Helper()
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func ok(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// seed fills every part of the contract: agents, a selection,
// destinations, a rule with its destinations, history, threshold state,
// a snapshot, settings and the first administrator.
func seed(t *testing.T, s store.Store) {
	t.Helper()
	ctx := context.Background()
	a := must[store.Agent](t)(s.Agents().Create(ctx, store.NewAgent{Name: "edge", URL: "http://edge:5000", Token: "agent-token", Tags: []string{"eu"}}))
	if _, err := s.Selection().Set(ctx, userID, []string{a.ID}); err != nil {
		t.Fatal(err)
	}
	d := must[store.Destination](t)(s.Destinations().Create(ctx, store.DestinationInput{Name: "hook", Type: store.DestinationWebhook, URL: "https://hooks.invalid/1", Enabled: true}))
	th := 2.5
	r := must[store.Rule](t)(s.AlertRules().Create(ctx, store.RuleInput{
		Name: "errors", Enabled: true, AgentID: a.ID, DestinationIDs: []string{d.ID}, TriggerType: store.TriggerThreshold,
		Parameters: []store.RuleParameter{{Parameter: "error_rate", Enabled: true, Threshold: &th}},
	}))
	base := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for i := range 3 {
		must[store.Delivery](t)(s.DeliveryHistory().Append(ctx, store.Delivery{RuleID: r.ID, DestinationID: d.ID, AgentID: a.ID,
			Status: store.DeliverySuccess, Payload: "{}", CreatedAt: base.Add(time.Duration(i) * time.Hour)}))
	}
	ok(t, s.ThresholdState().Set(ctx, r.ID, a.ID, true))
	must[store.Snapshot](t)(s.Snapshots().Put(ctx, store.Snapshot{RuleID: r.ID, AgentID: a.ID, MetricsJSON: `{"requests":10}`,
		WindowStart: base, WindowEnd: base.Add(5 * time.Minute), CreatedAt: base, ExpiresAt: base.Add(10 * 365 * 24 * time.Hour)}))
	ok(t, s.Settings().Set(ctx, "ui", []byte(`{"theme":"stone"}`)))
	must[store.User](t)(s.Setup().Complete(ctx, store.NewAdmin{Username: "admin", PasswordHash: "$argon2id$v=19$synthetic"}))
}

// mutate changes every part seed filled.
func mutate(t *testing.T, s store.Store) {
	t.Helper()
	ctx := context.Background()
	agents := must[[]store.Agent](t)(s.Agents().List(ctx))
	ok(t, s.Selection().Clear(ctx, userID))
	must[store.Agent](t)(s.Agents().Create(ctx, store.NewAgent{Name: "new", URL: "http://new:5000"}))
	for _, d := range must[[]store.Destination](t)(s.Destinations().List(ctx)) {
		ok(t, s.Destinations().Delete(ctx, d.ID))
	}
	rules := must[[]store.Rule](t)(s.AlertRules().List(ctx))
	ok(t, s.ThresholdState().Set(ctx, rules[0].ID, agents[0].ID, false))
	must[store.Delivery](t)(s.DeliveryHistory().Append(ctx, store.Delivery{Status: store.DeliveryFailed, ErrorMessage: "timeout", Payload: "{}"}))
	ok(t, s.Settings().Set(ctx, "retention", []byte(`30`)))
	ok(t, s.Settings().Delete(ctx, "ui"))
}

// contents is everything the contract's read methods return.
type contents struct {
	Agents       []store.Agent
	Credentials  map[string]string
	Selection    string
	Destinations []store.Destination
	Rules        []store.Rule
	History      []store.Delivery
	Thresholds   map[string][]store.Threshold
	Snapshots    map[string][]store.Snapshot
	Settings     map[string]string
	Setup        store.SetupState
}

// readAll reads every part of the contract with its read operations; any
// error fails the test.
func readAll(t *testing.T, s store.Store) contents {
	t.Helper()
	ctx := context.Background()
	c := contents{Credentials: map[string]string{}, Thresholds: map[string][]store.Threshold{},
		Snapshots: map[string][]store.Snapshot{}, Settings: map[string]string{}}
	c.Agents = must[[]store.Agent](t)(s.Agents().List(ctx))
	for _, a := range c.Agents {
		if a.HasToken {
			c.Credentials[a.ID] = must[string](t)(s.Agents().Credential(ctx, a.ID))
		}
	}
	if sel, err := s.Selection().Get(ctx, userID); err == nil {
		c.Selection = strings.Join(sel.AgentIDs, ",")
	}
	c.Destinations = must[[]store.Destination](t)(s.Destinations().List(ctx))
	c.Rules = must[[]store.Rule](t)(s.AlertRules().List(ctx))
	c.History = must[[]store.Delivery](t)(s.DeliveryHistory().List(ctx, store.HistoryQuery{Limit: 100000}))
	for _, r := range c.Rules {
		c.Thresholds[r.ID] = must[[]store.Threshold](t)(s.ThresholdState().List(ctx, r.ID))
		c.Snapshots[r.ID] = must[[]store.Snapshot](t)(s.Snapshots().ListForRule(ctx, r.ID, time.Date(2026, 12, 1, 0, 1, 0, 0, time.UTC)))
	}
	for _, k := range settingKeys {
		if v, err := s.Settings().Get(ctx, k); err == nil {
			c.Settings[k] = string(v)
		}
	}
	c.Setup = must[store.SetupState](t)(s.Setup().State(ctx))
	return c
}

func sameContents(t *testing.T, got, want contents) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("state after restore differs from the backup point:\n got  %+v\n want %+v", got, want)
	}
}
