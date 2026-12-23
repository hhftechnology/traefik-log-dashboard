package policy

import (
	"context"
	"testing"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/auth"
)

// TestTokenAgentLimitNarrowsAccess: an API token limited to agents sees
// only the agents in both its list and its user's access, and never every
// agent, even for an administrator.
func TestTokenAgentLimitNarrowsAccess(t *testing.T) {
	admin := Subject{Role: Admin, AgentLimit: []string{"agt_a"}}
	if admin.SeesEveryAgent() || !admin.SeesAgent("agt_a") || admin.SeesAgent("agt_b") {
		t.Fatalf("limited admin token: every=%v a=%v b=%v", admin.SeesEveryAgent(), admin.SeesAgent("agt_a"), admin.SeesAgent("agt_b"))
	}
	viewer := Subject{Role: Viewer, Agents: []string{"agt_a"}, AgentLimit: []string{"agt_a", "agt_c"}}
	if !viewer.SeesAgent("agt_a") || viewer.SeesAgent("agt_c") {
		t.Fatal("a token limit must not add an agent its user may not see")
	}
	if !Can(viewer, LogsRead, "agt_a") || Can(viewer, LogsRead, "agt_c") {
		t.Fatal("Can ignores the token's agent limit")
	}
	if got, err := AllowedAgents(admin, LogsRead, nil, []string{"agt_a", "agt_b"}); err != nil || len(got) != 1 || got[0] != "agt_a" {
		t.Fatalf("allowed agents = %v (%v), want only agt_a", got, err)
	}
	none := Subject{Role: Admin, AgentLimit: []string{}}
	if none.SeesAgent("agt_a") {
		t.Fatal("an empty agent limit must see no agent")
	}
}

func TestSourcesCarryTokenLimits(t *testing.T) {
	p := auth.Principal{ID: "usr_1", Role: Viewer, TokenID: "0123456789abcdef", Scopes: []string{LogsRead}, AgentIDs: []string{"agt_a"}}
	for name, src := range map[string]Source{"role only": RoleOnly{}, "store without access": StoreSource{}} {
		sub, err := src.Subject(context.Background(), p)
		if err != nil {
			t.Fatal(err)
		}
		if len(sub.AgentLimit) != 1 || sub.AgentLimit[0] != "agt_a" || len(sub.Scopes) != 1 {
			t.Errorf("%s: subject = %+v", name, sub)
		}
	}
}
