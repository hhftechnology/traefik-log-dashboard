package app

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/config"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/httpapi"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/identity"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/logging"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/statedir"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store/sqlite"
)

func openTestStore(t *testing.T) *sqlite.Store {
	t.Helper()
	ctx := context.Background()
	st, err := statedir.Open(ctx, statedir.Options{Dir: filepath.Join(t.TempDir(), "state")})
	if err != nil {
		t.Fatal(err)
	}
	s, err := sqlite.Open(ctx, sqlite.Options{Dir: st.Dir, InstallID: st.Marker.InstallID})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// TestPartsBeforeTheStoreOpens checks what each part answers while the
// API is already up and the store is not.
func TestPartsBeforeTheStoreOpens(t *testing.T) {
	ctx := context.Background()
	a := mustNew(t, loadWith(t, nil))
	if _, err := a.health.Health(ctx, "a1"); !errors.Is(err, errNoChecker) {
		t.Errorf("health = %v", err)
	}
	if _, err := a.health.CheckNow(ctx, "a1"); !errors.Is(err, errNoChecker) {
		t.Errorf("check now = %v", err)
	}
	if _, err := a.agentOps.AgentClient(ctx, "a1"); !errors.Is(err, errNoAgentOps) {
		t.Errorf("agent client = %v", err)
	}
	if list, err := a.agentVersions(ctx); list != nil || err != nil {
		t.Errorf("agent versions = %v, %v", list, err)
	}
	if a.audit.get() != nil || a.metrics.source() != nil || a.retention.get() != nil {
		t.Error("a part that needs the store is in place without it")
	}
	a.agentsChanged() // nothing to tell yet
}

func TestAgentClients(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	a := mustNew(t, loadWith(t, nil))
	a.UseAgentOps(s.Agents())
	if _, err := a.agentOps.AgentClient(ctx, "a1"); !errors.Is(err, httpapi.ErrAgentNotFound) {
		t.Errorf("unknown agent = %v", err)
	}
	if _, err := s.Agents().Create(ctx, store.NewAgent{ID: "a1", Name: "a1", URL: "http://192.0.2.1:5000", Token: "synthetic-agent-token"}); err != nil {
		t.Fatal(err)
	}
	first, err := a.agentOps.AgentClient(ctx, "a1")
	if err != nil {
		t.Fatal(err)
	}
	if again, err := a.agentOps.AgentClient(ctx, "a1"); err != nil || again != first {
		t.Errorf("the client was not kept: %v", err)
	}
	url := "http://192.0.2.2:5000"
	if _, err := s.Agents().Update(ctx, "a1", store.AgentPatch{URL: &url}); err != nil {
		t.Fatal(err)
	}
	if moved, err := a.agentOps.AgentClient(ctx, "a1"); err != nil || moved == first {
		t.Errorf("the client still has the old URL: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := a.agentOps.AgentClient(ctx, "a1"); err == nil || errors.Is(err, httpapi.ErrAgentNotFound) {
		t.Errorf("client with the store closed = %v", err)
	}
	if err := destinationSecretsCheck(s, nil)(ctx); err == nil {
		t.Error("the destination check passes without the store")
	}
	if _, err := (&metricsSource{agents: s.Agents()}).Agents(ctx); err == nil {
		t.Error("agents were listed without the store")
	}
}

func TestAccountsReplaced(t *testing.T) {
	a := mustNew(t, loadWith(t, nil))
	s := openTestStore(t)
	for range 2 {
		svc, err := identity.NewService(identity.ServiceOptions{Store: s})
		if err != nil {
			t.Fatal(err)
		}
		a.UseAccounts(svc)
		if a.accounts.get() != svc {
			t.Error("the service given last is not in use")
		}
	}
	a.stopWork()
	a.workers.Wait()
}

func TestGeoIPKeyFile(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	const secret = "synthetic-geoip-key"
	for name, path := range map[string]string{
		"missing":   filepath.Join(dir, "missing"),
		"directory": dir,
		"too long":  write("long", strings.Repeat("k", 1025)),
		"two lines": write("lines", secret+"\n"+secret),
		"empty":     write("empty", "\n"),
	} {
		var logs strings.Builder
		ps := geoProviders([]config.GeoIPProvider{{Kind: "ip2location", KeyFile: path}}, logging.New(&logs, slog.LevelInfo))
		if len(ps) != 0 || !strings.Contains(logs.String(), "key file could not be read") || strings.Contains(logs.String(), secret) {
			t.Errorf("%s: %d providers, log %s", name, len(ps), logs.String())
		}
	}
	var logs strings.Builder
	good := []config.GeoIPProvider{{Kind: "synthetic"}, {Kind: "ip2location", KeyFile: write("good", secret+"\n")}}
	if ps := geoProviders(good, logging.New(&logs, slog.LevelInfo)); len(ps) != 1 || strings.Contains(logs.String(), secret) {
		t.Errorf("%d providers from a good key and an unknown kind, log %s", len(ps), logs.String())
	}
}

func TestSettingUnreadable(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	svc := &settingsService{kv: s.Settings()}
	if err := s.Settings().Set(ctx, "synthetic", []byte(`"text"`)); err != nil {
		t.Fatal(err)
	}
	var n int
	if ok, err := svc.read(ctx, "synthetic", &n); ok || err == nil {
		t.Errorf("text read as a number: %v, %v", ok, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if ok, err := svc.read(ctx, "synthetic", &n); ok || err == nil {
		t.Errorf("setting read without the store: %v, %v", ok, err)
	}
}
