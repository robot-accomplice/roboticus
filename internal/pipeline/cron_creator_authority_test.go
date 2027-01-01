package pipeline

import (
	"context"
	"testing"

	"roboticus/internal/agent/policy"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/pipeline/trace"
	"roboticus/internal/testutil"
)

// resolveCronRunClaim runs the authority stage exactly as a cron run does: PresetCron, no channel
// claim, and the job's stored creator authority on the input.
func resolveCronRunClaim(t *testing.T, creator *core.AuthorityLevel, threatCaution bool) core.SecurityClaim {
	t.Helper()
	pipe := New(PipelineDeps{SecurityClaimCfg: core.DefaultClaimSecurityConfig()})
	pc := &pipelineContext{
		cfg:           PresetCron(),
		input:         Input{CronCreatorAuthority: creator},
		session:       NewSession("cron-s1", "agent-1", "TestBot"),
		tr:            trace.NewTraceRecorder(),
		threatCaution: threatCaution,
	}
	pipe.stageAuthority(context.Background(), pc)
	if pc.session.SecurityClaim == nil {
		t.Fatal("authority stage attached no security claim")
	}
	if pc.session.Authority != pc.session.SecurityClaim.Authority {
		t.Fatalf("session authority %v disagrees with its claim %v", pc.session.Authority, pc.session.SecurityClaim.Authority)
	}
	return *pc.session.SecurityClaim
}

// bashDecision asks the real policy engine whether a turn holding claim may call bash.
func bashDecision(claim core.SecurityClaim) policy.DecisionResult {
	reg := agenttools.NewRegistry()
	reg.Register(&agenttools.BashTool{})
	engine := policy.NewEngine(policy.DefaultConfig())
	return engine.EvaluateWithTools(&policy.ToolCallRequest{
		ToolName:      "bash",
		Arguments:     `{"command":"echo hi"}`,
		Authority:     claim.Authority,
		SecurityClaim: &claim,
	}, reg)
}

// The defect: a job a Peer wrote ran at SelfGenerated, which clears the RiskDangerous gate, so
// the Peer's payload could call bash. Capped at the creator's authority, the run is Peer and the
// policy engine refuses bash for the whole turn.
func TestCronRun_PeerCreatedJobCannotReachDangerousTools(t *testing.T) {
	peer := core.AuthorityPeer
	claim := resolveCronRunClaim(t, &peer, false)
	if claim.Authority != core.AuthorityPeer {
		t.Fatalf("Peer-created cron job resolved to %v; it must run at Peer", claim.Authority)
	}
	if claim.Ceiling > core.AuthorityPeer {
		t.Fatalf("Peer-created cron job kept ceiling %v; nothing downstream may lift it above Peer", claim.Ceiling)
	}
	if decision := bashDecision(claim); !decision.Denied() {
		t.Fatal("policy engine allowed bash in a turn running a Peer-written cron payload")
	}

	// Guard: the same engine allows bash at the authority an uncapped cron run gets, so the
	// denial above comes from the cap and not from some unrelated rule.
	if decision := bashDecision(resolveCronRunClaim(t, nil, false)); decision.Denied() {
		t.Fatalf("guard broken: uncapped cron run was denied bash (%s: %s)", decision.Rule, decision.Reason)
	}
}

// An Operator-created job is not raised to Operator: the cron ceiling stays SelfGenerated.
func TestCronRun_OperatorCreatedJobStaysAtSelfGenerated(t *testing.T) {
	op := core.AuthorityOperator
	if got := resolveCronRunClaim(t, &op, false).Authority; got != core.AuthoritySelfGenerated {
		t.Fatalf("Operator-created cron job resolved to %v; a cron run must never exceed SelfGenerated", got)
	}
}

// A job created before migration 100 has a NULL creator_authority. It must keep running exactly
// as before the fix, or every existing operator job breaks on upgrade.
func TestCronRun_LegacyJobKeepsSelfGenerated(t *testing.T) {
	legacy := db.CronCreatorAuthorityFromColumn(nil)
	if got := resolveCronRunClaim(t, &legacy, false).Authority; got != core.AuthoritySelfGenerated {
		t.Fatalf("legacy cron job (NULL creator_authority) resolved to %v; upgrade must preserve SelfGenerated", got)
	}
}

// The creator cap composes with the injection-caution cap: both lower, neither raises.
func TestCronRun_ThreatCautionStillCapsBelowCreator(t *testing.T) {
	peer := core.AuthorityPeer
	claim := resolveCronRunClaim(t, &peer, true)
	if claim.Authority != core.AuthorityExternal || !claim.ThreatDowngraded {
		t.Fatalf("caution-flagged Peer cron run = %v (downgraded=%v); want External from the caution ceiling", claim.Authority, claim.ThreatDowngraded)
	}
}

// The pipeline's scheduler direct stage writes a cron job straight from message text. The job
// must record the claim of the turn that wrote it, so a Peer's message cannot schedule work that
// later runs at SelfGenerated.
func TestSchedulerDirectMutation_RecordsTurnClaimAuthority(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	// The stage records a tool-call proof against the turn, so the turn must exist.
	if _, err := store.ExecContext(ctx, `INSERT INTO sessions (id, agent_id, scope_key) VALUES ('s-direct', 'agent-1', 'telegram:chat-9')`); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	if _, err := store.ExecContext(ctx, `INSERT INTO turns (id, session_id) VALUES ('turn-direct', 's-direct')`); err != nil {
		t.Fatalf("seed turn: %v", err)
	}
	pipe := New(PipelineDeps{Store: store})
	pc := &pipelineContext{
		turnID:   "turn-direct",
		cfg:      PresetChannel("telegram"),
		input:    Input{Platform: "telegram", ChatID: "chat-9", SenderID: "peer-9", AgentID: "agent-1"},
		content:  "Create a cron job named tick-check every 5 minutes with plain task payload record tick",
		session:  NewSession("s-direct", "agent-1", "TestBot"),
		tr:       trace.NewTraceRecorder(),
		secClaim: core.SecurityClaim{Authority: core.AuthorityPeer, Ceiling: core.AuthorityOperator},
	}
	outcome, err := pipe.stageSchedulerDirectMutation(context.Background(), pc)
	if err != nil || outcome == nil {
		t.Fatalf("direct cron create did not run: outcome=%v err=%v", outcome, err)
	}
	var id string
	if err := store.QueryRowContext(context.Background(), `SELECT id FROM cron_jobs WHERE name = 'tick-check'`).Scan(&id); err != nil {
		t.Fatalf("direct cron create stored no job: %v", err)
	}
	got, err := db.NewCronRepository(store).CreatorAuthority(context.Background(), id)
	if err != nil {
		t.Fatalf("read creator authority: %v", err)
	}
	if got != core.AuthorityPeer {
		t.Fatalf("scheduler direct stage recorded creator authority %v; want the turn claim (Peer)", got)
	}
}
