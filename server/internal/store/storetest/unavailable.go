package storetest

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/store"
)

// ErrInjected is the failure Faults puts in place of a database answer.
var ErrInjected = errors.New("synthetic database fault")

// Faults makes one database call fail. An engine's test puts it between
// the store and the database and calls Step before each call it passes on.
type Faults struct {
	mu   sync.Mutex
	left int
	hit  bool
	// Blank says the failure is a row whose columns are all NULL. Where
	// NULL has a meaning the store may take it as one, so an operation is
	// then only required to go on working afterwards.
	Blank bool
}

// Arm makes the n-th call from now fail; zero lets every call through.
func (f *Faults) Arm(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.left, f.hit = n, false
}

// Step counts one call and returns ErrInjected when it is the one to fail.
func (f *Faults) Step() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.left == 0 {
		return nil
	}
	f.left--
	if f.left > 0 {
		return nil
	}
	f.hit = true
	return ErrInjected
}

// Hit reports whether the armed failure happened.
func (f *Faults) Hit() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hit
}

// storeCall is one use of the store that must succeed on a healthy
// database, given the calls before it.
type storeCall struct {
	name string
	run  func(ctx context.Context) error
}

// RunUnavailable makes every store operation meet a database failure at
// each of its database calls in turn. A failure must come back as
// store.ErrUnavailable, never as success or as another answer such as
// "not found", and must leave nothing behind: the same operation then
// succeeds once the database answers again.
func RunUnavailable(t *testing.T, s store.Store, f *Faults) {
	const maxCalls = 500
	for _, c := range storeCalls(s) {
		for n := 1; ; n++ {
			if n > maxCalls {
				t.Fatalf("%s: still failing after %d database calls", c.name, maxCalls)
			}
			f.Arm(n)
			err := c.run(context.Background())
			hit := f.Hit()
			f.Arm(0)
			if !hit {
				if err != nil {
					t.Errorf("%s: fails on a healthy database, after %d failed tries: %v", c.name, n-1, err)
				}
				break
			}
			if f.Blank {
				if err == nil {
					break // done, with NULL taken as a value
				}
				continue
			}
			if !errors.Is(err, store.ErrUnavailable) {
				t.Errorf("%s: database call %d failed, the store answered %v; want ErrUnavailable", c.name, n, err)
			}
		}
	}
}

// storeCalls uses every domain of the store, in an order in which each
// call finds what it needs.
func storeCalls(s store.Store) []storeCall {
	// Ahead of the store's own clock for the whole run, so what it queues is
	// due. Rounding up to the next minute alone could leave under a second.
	now := time.Now().UTC().Truncate(time.Minute).Add(10 * time.Minute)
	later := now.Add(time.Hour)
	day := now.Truncate(24 * time.Hour)
	hash := func(c string) string { return strings.Repeat(c, 64) }
	str := func(v string) *string { return &v }
	yes := true
	var admin, user, linked store.User
	var agent, second store.Agent
	var dest store.Destination
	var rule store.Rule
	var ses store.Session
	var run store.AlertRun
	var item store.OutboxItem
	var event store.AlertEvent
	const issuer = "https://idp.example.com"

	page := func(ctx context.Context) context.Context {
		return store.WithAudit(ctx, store.AuditEvent{ActorKind: "user", ActorID: admin.ID, Action: "agent.updated",
			TargetKind: "agent", TargetID: agent.ID, Outcome: store.AuditSuccess})
	}
	one := func([]byte) ([]byte, int64, error) { return []byte{1}, 1, nil }
	// fill writes two days of summaries, coverage and two archive records.
	fill := func(ctx context.Context, tx store.Tx) error {
		for d := range 2 {
			if err := s.Summaries().MergeTx(ctx, tx, store.LevelDay, agent.ID, day.Add(time.Duration(-24*d)*time.Hour), one); err != nil {
				return err
			}
		}
		if err := s.Summaries().CoverTx(ctx, tx, agent.ID, now, time.Minute); err != nil {
			return err
		}
		return s.Archive().InsertTx(ctx, tx, []store.ArchiveRecord{
			{AgentID: agent.ID, Time: now, ClientIP: "192.0.2.1", Method: "GET", Path: "/", Bytes: 10},
			{AgentID: agent.ID, Time: now.Add(time.Second), Bytes: 10},
		})
	}
	commit := func(end time.Time, prev time.Time) func(context.Context) error {
		return func(ctx context.Context) error {
			st := store.AlertState{RuleID: rule.ID, AgentID: agent.ID, Status: store.AlertBreached, Since: end, WindowEnd: end, FiredWindowEnd: end}
			return s.AlertStates().Commit(ctx, store.AlertCommit{State: st, Prev: prev, EvaluatedAt: end, Triggered: true}, func(tx store.AlertTx) error {
				ev, err := tx.AddEvent(ctx, store.AlertEvent{RuleID: rule.ID, RuleName: rule.Name, AgentID: agent.ID, Kind: store.TriggerThreshold,
					WindowStart: end.Add(-5 * time.Minute), WindowEnd: end, Complete: true, Payload: `{}`})
				if err != nil {
					return err
				}
				event = ev
				_, err = tx.EnqueueDeliveries(ctx, ev)
				return err
			})
		}
	}
	claim := func(ctx context.Context) error {
		l, err := s.Outbox().Claim(ctx, store.OutboxClaim{Owner: "w1", Now: now, Lease: time.Minute, Limit: 5, Types: []string{store.DestinationDiscord}})
		if err == nil && len(l) != 1 {
			return fmt.Errorf("claimed %d items, want 1", len(l))
		}
		if err == nil {
			item = l[0].Item
		}
		return err
	}
	begin := func(ctx context.Context) error { _, err := s.Outbox().Begin(ctx, item.ID, "w1", now); return err }
	finish := func(state, outcome string) func(context.Context) error {
		return func(ctx context.Context) error {
			return s.Outbox().Finish(ctx, store.OutboxFinish{ID: item.ID, Owner: "w1", State: state, NextAttemptAt: now,
				Attempt: store.DeliveryAttempt{ItemID: item.ID, Attempt: 1, StartedAt: now, FinishedAt: now, Outcome: outcome}})
		}
	}

	calls := []storeCall{
		{"ping", s.Ping},
		{"setup state", func(ctx context.Context) error { _, err := s.Setup().State(ctx); return err }},
		{"complete setup", func(ctx context.Context) (err error) {
			admin, err = s.Setup().Complete(ctx, store.NewAdmin{Username: "admin", PasswordHash: "hash"})
			return err
		}},
		{"create user", func(ctx context.Context) (err error) {
			user, err = s.Users().Create(ctx, store.NewUser{Username: "second", DisplayName: str("Second"), Role: store.RoleAdmin, PasswordHash: "hash"})
			return err
		}},
		{"list users", func(ctx context.Context) error { _, err := s.Users().List(ctx, "", 10); return err }},
		{"get user", func(ctx context.Context) error { _, err := s.Users().Get(ctx, user.ID); return err }},
		{"credential", func(ctx context.Context) error { _, err := s.Users().Credential(ctx, "second"); return err }},
		{"credential by ID", func(ctx context.Context) error { _, err := s.Users().CredentialByID(ctx, user.ID); return err }},
		{"record sign-in", func(ctx context.Context) error { return s.Users().RecordSignIn(ctx, user.ID, now, "") }},
		{"record sign-in and rehash", func(ctx context.Context) error { return s.Users().RecordSignIn(ctx, user.ID, now, "hash2") }},
		{"create session", func(ctx context.Context) (err error) {
			ses, err = s.Sessions().Create(ctx, store.NewSession{IDHash: hash("a"), UserID: user.ID, CreatedAt: now, IdleExpiresAt: later, AbsoluteExpiresAt: later, IPPrefix: "192.0.2.0/24", UserAgent: "test"})
			return err
		}},
		{"look up session", func(ctx context.Context) error { _, _, err := s.Sessions().Lookup(ctx, hash("a")); return err }},
		{"touch session", func(ctx context.Context) error { return s.Sessions().Touch(ctx, ses.ID, now, later) }},
		{"list sessions", func(ctx context.Context) error { _, err := s.Sessions().List(ctx, user.ID, now); return err }},
		{"revoke session", func(ctx context.Context) error { return s.Sessions().Revoke(ctx, user.ID, ses.ID, now) }},
		{"revoke sessions", func(ctx context.Context) error { _, err := s.Sessions().RevokeUser(ctx, user.ID, "", now); return err }},
		{"prune sessions", func(ctx context.Context) error { _, err := s.Sessions().Prune(ctx, now); return err }},

		{"create agent", func(ctx context.Context) (err error) {
			agent, err = s.Agents().Create(ctx, store.NewAgent{Name: "edge", URL: "http://edge.example.com:5000", Token: "synthetic"})
			return err
		}},
		{"create second agent", func(ctx context.Context) (err error) {
			second, err = s.Agents().Create(ctx, store.NewAgent{Name: "far", URL: "http://far.example.com:5000"})
			return err
		}},
		{"list agents", func(ctx context.Context) error { _, err := s.Agents().List(ctx); return err }},
		{"get agent", func(ctx context.Context) error { _, err := s.Agents().Get(ctx, agent.ID); return err }},
		{"agent credential", func(ctx context.Context) error { _, err := s.Agents().Credential(ctx, agent.ID); return err }},
		{"update agent and audit it", func(ctx context.Context) error {
			_, err := s.Agents().Update(page(ctx), agent.ID, store.AgentPatch{Name: str("edge-2")})
			return err
		}},
		{"sync environment agents", func(ctx context.Context) error {
			_, err := s.Agents().SyncEnv(ctx, []store.EnvAgent{{ID: "env-1", Name: "one", URL: "http://one.example.com:5000"}, {ID: "env-2", Name: "two", URL: "http://two.example.com:5000"}})
			return err
		}},
		{"sync environment agents again", func(ctx context.Context) error {
			_, err := s.Agents().SyncEnv(ctx, []store.EnvAgent{{ID: "env-1", Name: "uno", URL: "http://one.example.com:5000", Token: "synthetic"}})
			return err
		}},
		{"disable agents", func(ctx context.Context) error {
			_, err := s.Agents().Bulk(ctx, store.BulkDisable, []string{second.ID, "missing", "env-1"})
			return err
		}},
		{"enable agents", func(ctx context.Context) error {
			_, err := s.Agents().Bulk(ctx, store.BulkEnable, []string{second.ID})
			return err
		}},
		{"import agents", func(ctx context.Context) error {
			_, err := s.Agents().Import(ctx, []store.NewAgent{{Name: "far-2", URL: "http://far.example.com:5000", Token: "synthetic"}, {Name: "new", URL: "http://new.example.com:5000"}},
				store.ImportOptions{Replace: true})
			return err
		}},
		{"select agents", func(ctx context.Context) error {
			_, err := s.Selection().Set(ctx, user.ID, []string{agent.ID, second.ID})
			return err
		}},
		{"read selection", func(ctx context.Context) error { _, err := s.Selection().Get(ctx, user.ID); return err }},
		{"grant access", func(ctx context.Context) error {
			return s.Access().Set(ctx, user.ID, store.UserAccess{AgentIDs: []string{agent.ID, second.ID}, Grants: []string{"logs:read"}}, admin.ID, now)
		}},
		{"read access", func(ctx context.Context) error { _, err := s.Access().Get(ctx, user.ID); return err }},

		{"create token", func(ctx context.Context) error {
			_, err := s.APITokens().Create(ctx, store.NewAPIToken{ID: "tok_1", UserID: user.ID, Name: "one", SecretHash: hash("b"), Scopes: []string{"logs:read"}, AgentIDs: []string{agent.ID}, CreatedAt: now, ExpiresAt: later})
			return err
		}},
		{"look up token", func(ctx context.Context) error { _, _, _, err := s.APITokens().Lookup(ctx, "tok_1"); return err }},
		{"list tokens", func(ctx context.Context) error { _, err := s.APITokens().List(ctx, user.ID, now); return err }},
		{"touch token", func(ctx context.Context) error { return s.APITokens().Touch(ctx, "tok_1", now) }},
		{"revoke token", func(ctx context.Context) error { return s.APITokens().Revoke(ctx, user.ID, "tok_1", now) }},
		{"revoke tokens", func(ctx context.Context) error { _, err := s.APITokens().RevokeUser(ctx, user.ID, now); return err }},

		{"begin authenticator", func(ctx context.Context) error {
			return s.SecondFactors().BeginTOTP(ctx, user.ID, "sealed", "key-1", now)
		}},
		{"confirm authenticator", func(ctx context.Context) error {
			return s.SecondFactors().ConfirmTOTP(ctx, user.ID, "sealed", 1, now, []string{hash("c"), hash("d")})
		}},
		{"read authenticator", func(ctx context.Context) error { _, err := s.SecondFactors().TOTP(ctx, user.ID); return err }},
		{"accept code", func(ctx context.Context) error { return s.SecondFactors().AcceptTOTPStep(ctx, user.ID, 2) }},
		{"use recovery code", func(ctx context.Context) error {
			return s.SecondFactors().UseRecoveryCode(ctx, user.ID, hash("c"), now)
		}},
		{"replace recovery codes", func(ctx context.Context) error {
			return s.SecondFactors().ReplaceRecoveryCodes(ctx, user.ID, []string{hash("e")}, now)
		}},
		{"count recovery codes", func(ctx context.Context) error {
			_, err := s.SecondFactors().RecoveryCodesLeft(ctx, user.ID)
			return err
		}},
		{"count sealed secrets", func(ctx context.Context) error { _, err := s.SecondFactors().SecretsNotUnder(ctx, "key-2"); return err }},
		{"disable authenticator", func(ctx context.Context) error { return s.SecondFactors().DisableTOTP(ctx, user.ID) }},

		{"begin OpenID Connect sign-in", func(ctx context.Context) error {
			return s.OIDC().CreatePending(ctx, store.OIDCPending{StateHash: hash("1"), BindingHash: hash("2"), Nonce: "n", PKCEVerifier: "v", ClientKind: store.OIDCClientWeb, CreatedAt: now, ExpiresAt: later})
		}},
		{"take OpenID Connect sign-in", func(ctx context.Context) error { _, err := s.OIDC().TakePending(ctx, hash("1"), now); return err }},
		{"create linked user", func(ctx context.Context) (err error) {
			linked, err = s.OIDC().CreateUserWithIdentity(ctx, store.NewUser{Username: "linked", Role: store.RoleViewer, PasswordHash: "hash"}, issuer, "sub-1")
			return err
		}},
		{"link identity", func(ctx context.Context) error { _, err := s.OIDC().Link(ctx, user.ID, issuer, "sub-2"); return err }},
		{"find identity", func(ctx context.Context) error { _, _, err := s.OIDC().Identity(ctx, issuer, "sub-1"); return err }},
		{"list identities", func(ctx context.Context) error { _, err := s.OIDC().Identities(ctx, linked.ID); return err }},
		{"record OpenID Connect sign-in", func(ctx context.Context) error { return s.OIDC().RecordSignIn(ctx, issuer, "sub-1", now) }},
		{"create app code", func(ctx context.Context) error {
			return s.OIDC().CreateAppCode(ctx, store.OIDCAppCode{CodeHash: hash("3"), UserID: linked.ID, AppChallenge: "c", CreatedAt: now, ExpiresAt: later})
		}},
		{"take app code", func(ctx context.Context) error { _, err := s.OIDC().TakeAppCode(ctx, hash("3"), now); return err }},
		{"prune sign-ins", func(ctx context.Context) error { _, err := s.OIDC().Prune(ctx, now); return err }},

		{"create destination", func(ctx context.Context) (err error) {
			dest, err = s.Destinations().Create(ctx, store.DestinationInput{Name: "ops", Type: store.DestinationDiscord, URL: "sealed", SecretKeyID: "key-1", Target: "hooks.example.com", Enabled: true})
			return err
		}},
		{"list destinations", func(ctx context.Context) error { _, err := s.Destinations().List(ctx); return err }},
		{"get destination", func(ctx context.Context) error { _, err := s.Destinations().Get(ctx, dest.ID); return err }},
		{"update destination", func(ctx context.Context) error {
			_, err := s.Destinations().Update(ctx, dest.ID, store.DestinationInput{Name: "ops-2", Type: store.DestinationDiscord, URL: "sealed", SecretKeyID: "key-1", Target: "hooks.example.com", Enabled: true})
			return err
		}},
		{"count sealed destinations", func(ctx context.Context) error { _, err := s.Destinations().SecretsNotUnder(ctx, ""); return err }},
		{"create rule", func(ctx context.Context) (err error) {
			rule, err = s.AlertRules().Create(ctx, ruleInput(agent.ID, dest.ID))
			return err
		}},
		{"list rules", func(ctx context.Context) error { _, err := s.AlertRules().List(ctx); return err }},
		{"get rule", func(ctx context.Context) error { _, err := s.AlertRules().Get(ctx, rule.ID); return err }},
		{"update rule", func(ctx context.Context) error {
			_, err := s.AlertRules().Update(ctx, rule.ID, ruleInput(agent.ID, dest.ID))
			return err
		}},
		{"mark rule evaluated", func(ctx context.Context) error { return s.AlertRules().MarkEvaluated(ctx, rule.ID, now, &now) }},
		{"append delivery", func(ctx context.Context) error {
			_, err := s.DeliveryHistory().Append(ctx, store.Delivery{RuleID: rule.ID, DestinationID: dest.ID, AgentID: agent.ID, Status: store.DeliverySuccess, Payload: "{}"})
			return err
		}},
		{"list deliveries", func(ctx context.Context) error {
			_, err := s.DeliveryHistory().List(ctx, store.HistoryQuery{RuleID: rule.ID, Before: &later})
			return err
		}},
		{"prune deliveries", func(ctx context.Context) error {
			_, err := s.DeliveryHistory().Prune(ctx, now.Add(-time.Hour))
			return err
		}},
		{"set threshold", func(ctx context.Context) error { return s.ThresholdState().Set(ctx, rule.ID, agent.ID, true) }},
		{"get threshold", func(ctx context.Context) error { _, err := s.ThresholdState().Get(ctx, rule.ID, agent.ID); return err }},
		{"list thresholds", func(ctx context.Context) error { _, err := s.ThresholdState().List(ctx, rule.ID); return err }},
		{"put snapshot", func(ctx context.Context) error {
			_, err := s.Snapshots().Put(ctx, store.Snapshot{RuleID: rule.ID, AgentID: agent.ID, MetricsJSON: "{}", WindowStart: now.Add(-time.Minute), WindowEnd: now, ExpiresAt: later})
			return err
		}},
		{"list snapshots", func(ctx context.Context) error { _, err := s.Snapshots().ListForRule(ctx, rule.ID, now); return err }},
		{"prune snapshots", func(ctx context.Context) error { _, err := s.Snapshots().PruneExpired(ctx, now); return err }},

		{"raise alert", commit(now, time.Time{})},
		{"list alert states", func(ctx context.Context) error { _, err := s.AlertStates().List(ctx, rule.ID); return err }},
		{"list alert events", func(ctx context.Context) error { _, err := s.AlertStates().Events(ctx, rule.ID); return err }},
		{"claim delivery", claim},
		{"release deliveries", func(ctx context.Context) error { _, err := s.Outbox().Release(ctx, "w1", now); return err }},
		{"claim delivery again", claim},
		{"begin delivery", begin},
		{"finish delivery", finish(store.OutboxUncertain, store.AttemptUncertain)},
		{"requeue delivery", func(ctx context.Context) error { return s.Outbox().Requeue(ctx, item.ID, now) }},
		{"list outbox", func(ctx context.Context) error {
			_, err := s.Outbox().List(ctx, store.OutboxQuery{EventID: event.ID, RuleID: rule.ID, State: store.OutboxPending, Limit: 5})
			return err
		}},
		{"list attempts", func(ctx context.Context) error { _, err := s.Outbox().Attempts(ctx, item.ID); return err }},
		{"list alert history", func(ctx context.Context) error {
			l, err := s.AlertHistory().List(ctx, store.AlertHistoryQuery{AgentIDs: []string{agent.ID}, RuleID: rule.ID, DestinationType: store.DestinationDiscord, From: day.Add(-24 * time.Hour), To: day.Add(48 * time.Hour)})
			if err == nil && len(l) != 1 {
				return fmt.Errorf("%d alerts, want 1", len(l))
			}
			return err
		}},
		{"alert statistics", func(ctx context.Context) error {
			_, err := s.AlertHistory().Stats(ctx, store.AlertHistoryStatsQuery{AgentIDs: []string{agent.ID}, From: day, To: day.Add(48 * time.Hour), Since: day})
			return err
		}},
		{"sweep outbox", func(ctx context.Context) error { _, err := s.Outbox().Sweep(ctx, later, time.Minute); return err }},
		{"prune alert history", func(ctx context.Context) error {
			_, err := s.AlertHistory().Prune(ctx, later.Add(48*time.Hour), 10)
			return err
		}},
		{"queue run", func(ctx context.Context) (err error) {
			// Queue stores the run, then reads it back: when only the read
			// fails, the run is queued and a second Queue is a conflict.
			if run, err = s.AlertRuns().Queue(ctx, []string{rule.ID}, now); errors.Is(err, store.ErrConflict) {
				run, err = s.AlertRuns().Next(ctx)
			}
			return err
		}},
		{"next run", func(ctx context.Context) error { _, err := s.AlertRuns().Next(ctx); return err }},
		{"start run", func(ctx context.Context) error { return s.AlertRuns().Start(ctx, run.ID, now) }},
		{"get run", func(ctx context.Context) error { _, err := s.AlertRuns().Get(ctx, run.ID); return err }},
		{"finish run", func(ctx context.Context) error {
			return s.AlertRuns().Finish(ctx, run.ID, now, store.RunSucceeded, 1, "")
		}},
		{"fail runs", func(ctx context.Context) error { _, err := s.AlertRuns().FailRunning(ctx, now, "restart"); return err }},
		{"acquire lease", func(ctx context.Context) error {
			_, err := s.SchedulerLease().Acquire(ctx, "alerts", "h1", now, time.Minute)
			return err
		}},
		{"release lease", func(ctx context.Context) error { return s.SchedulerLease().Release(ctx, "alerts", "h1") }},

		{"set setting", func(ctx context.Context) error { return s.Settings().Set(ctx, "k", []byte(`{"a":1}`)) }},
		{"get setting", func(ctx context.Context) error { _, err := s.Settings().Get(ctx, "k"); return err }},
		{"delete setting", func(ctx context.Context) error { return s.Settings().Delete(ctx, "k") }},
		{"append audit event", func(ctx context.Context) error {
			_, err := s.Audit().Append(ctx, store.AuditEvent{ActorKind: "system", Action: "test.done", Outcome: store.AuditSuccess})
			return err
		}},
		{"list audit events", func(ctx context.Context) error {
			from := now.Add(-time.Hour)
			_, err := s.Audit().List(ctx, store.AuditQuery{Action: "test.done", From: &from, To: &later})
			return err
		}},
		{"prune audit events", func(ctx context.Context) error {
			_, err := s.Audit().PruneOlderThan(ctx, now.Add(-time.Hour), 10)
			return err
		}},

		{"commit ingest batch", func(ctx context.Context) error {
			var applyErr error
			err := s.Ingest().Commit(ctx, store.IngestBatch{AgentID: agent.ID, Cursor: "c1",
				Progress: []store.IngestProgress{{Source: "src", Generation: 1, Offset: 1, Seq: 1}},
				Gaps:     []store.IngestGap{{Source: "src", Reason: store.GapRotated, FirstAt: now, LastAt: now}}}, func(ctx context.Context, tx store.Tx) error {
				applyErr = fill(ctx, tx)
				return applyErr
			})
			if applyErr != nil && errors.Is(err, applyErr) {
				// Commit hands back the error of its function as it is.
				return fmt.Errorf("%w: %v", store.ErrUnavailable, err)
			}
			return err
		}},
		{"read ingest state", func(ctx context.Context) error { _, err := s.Ingest().State(ctx, agent.ID); return err }},
		{"list gaps", func(ctx context.Context) error { _, err := s.Ingest().Gaps(ctx, agent.ID); return err }},
		{"cover", func(ctx context.Context) error {
			return s.Summaries().Cover(ctx, agent.ID, now.Add(30*time.Second), time.Minute)
		}},
		{"read summaries", func(ctx context.Context) error {
			_, err := s.Summaries().Range(ctx, store.LevelDay, []string{agent.ID}, day.Add(-48*time.Hour), later)
			return err
		}},
		{"read coverage", func(ctx context.Context) error {
			_, err := s.Summaries().Coverage(ctx, []string{agent.ID}, now.Add(-time.Hour), later)
			return err
		}},
		{"oldest summary", func(ctx context.Context) error {
			_, _, err := s.Summaries().Oldest(ctx, store.LevelDay, agent.ID)
			return err
		}},
		{"next agent to prune", func(ctx context.Context) error {
			_, _, err := s.Summaries().NextPruneAgent(ctx, store.PruneTarget(store.LevelDay), "")
			return err
		}},
		{"prune summaries", func(ctx context.Context) error {
			_, err := s.Summaries().PruneBatch(ctx, store.PruneTarget(store.LevelDay), agent.ID, day, 10)
			return err
		}},
		{"finish pruning", func(ctx context.Context) error {
			return s.Summaries().FinishPrune(ctx, store.PruneTarget(store.LevelDay), now)
		}},
		{"prune state", func(ctx context.Context) error {
			_, err := s.Summaries().PruneState(ctx, store.PruneTarget(store.LevelDay))
			return err
		}},
		{"search archive", func(ctx context.Context) error {
			_, err := s.Archive().Search(ctx, store.ArchiveQuery{AgentID: agent.ID, From: now.Add(-time.Hour), To: later, Limit: 10})
			return err
		}},
		{"count archive", func(ctx context.Context) error {
			_, err := s.Archive().Count(ctx, store.ArchiveQuery{AgentID: agent.ID, From: now.Add(-time.Hour), To: later, Limit: 10}, 100)
			return err
		}},
		{"archive usage", func(ctx context.Context) error { _, err := s.Archive().Usage(ctx); return err }},
		{"archive range", func(ctx context.Context) error { _, _, _, err := s.Archive().Range(ctx, agent.ID); return err }},
		{"archive newest ID", func(ctx context.Context) error { _, err := s.Archive().MaxID(ctx); return err }},
		{"delete from archive", func(ctx context.Context) error {
			_, _, err := s.Archive().DeleteBatch(ctx, store.ArchiveDelete{Before: later}, 1)
			return err
		}},

		{"demote user", func(ctx context.Context) error {
			_, err := s.Users().Update(ctx, user.ID, store.UserPatch{Role: str(store.RoleViewer), PasswordHash: str("hash3"), SetDisplayName: true})
			return err
		}},
		{"disable user", func(ctx context.Context) error {
			_, err := s.Users().Update(ctx, user.ID, store.UserPatch{Disabled: &yes})
			return err
		}},
		{"clear selection", func(ctx context.Context) error { return s.Selection().Clear(ctx, user.ID) }},
		{"delete user", func(ctx context.Context) error { return s.Users().Delete(ctx, user.ID) }},
		{"delete rule", func(ctx context.Context) error { return s.AlertRules().Delete(ctx, rule.ID) }},
		{"delete destination", func(ctx context.Context) error { return s.Destinations().Delete(ctx, dest.ID) }},
		{"delete agents", func(ctx context.Context) error {
			_, err := s.Agents().Bulk(ctx, store.BulkDelete, []string{second.ID})
			return err
		}},
		{"delete agent", func(ctx context.Context) error { return s.Agents().Delete(ctx, agent.ID) }},
	}
	return calls
}
