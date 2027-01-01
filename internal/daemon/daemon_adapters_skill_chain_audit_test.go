// Code organization: part of package daemon, split from daemon_adapters_control_test.go by responsibility to honor the ~500-line cap.
package daemon

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/agent"
	"roboticus/internal/agent/policy"
	"roboticus/internal/agent/skills"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/ledgervocab"
	"roboticus/internal/session"
	"roboticus/internal/testutil"
)

// KOP-200: a structured skill's tool chain is a second tool-execution sink beside the agent Loop.
// Every step it takes -- run, refused or failed -- must leave a tool_calls row an operator can read
// back after the fact, tied to the turn, the skill, the chain run and the step's position. Without
// these rows a chain that ran a tool, or was stopped from running one, is invisible to the audit
// route and to finalizeTurn's evidence ledger.

const chainAuditTurnID = "turn-chain-1"

func newChainAuditFixture(t *testing.T) (context.Context, *db.Store) {
	t.Helper()
	store := testutil.TempStore(t)
	ctx := context.Background()
	seedTurn(t, store, ctx, "s1", chainAuditTurnID)
	return core.WithTurnID(ctx, chainAuditTurnID), store
}

func chainSkill(name string, steps ...skills.ToolChainStep) *skills.Skill {
	return &skills.Skill{
		Type:     skills.Structured,
		Hash:     "hash-" + name,
		Manifest: skills.Manifest{Name: name, ToolChain: steps},
	}
}

func chainRows(t *testing.T, ctx context.Context, store *db.Store) []db.ToolCallRow {
	t.Helper()
	rows, err := db.NewToolsRepository(store).ListByTurn(ctx, chainAuditTurnID)
	if err != nil {
		t.Fatalf("list tool calls: %v", err)
	}
	return rows
}

func chainDenials(t *testing.T, ctx context.Context, store *db.Store) []db.PolicyDecision {
	t.Helper()
	rows, err := db.NewPolicyRepository(store).ListByTurn(ctx, chainAuditTurnID)
	if err != nil {
		t.Fatalf("list policy decisions: %v", err)
	}
	return rows
}

func operatorSession() *session.Session {
	sess := session.New("s1", "a1", "Bot")
	sess.Authority = core.AuthorityOperator
	return sess
}

func TestSkillChainAudit_EveryStepRecordedUnderOneChainRun(t *testing.T) {
	ctx, store := newChainAuditFixture(t)
	reg := agent.NewToolRegistry()
	reg.Register(&agenttools.EchoTool{})
	a := &skillAdapter{tools: reg, store: store, policy: policy.NewEngine(policy.DefaultConfig())}
	skill := chainSkill("double-echo",
		skills.ToolChainStep{ToolName: "echo", Params: map[string]string{"message": "{{input}}"}},
		skills.ToolChainStep{ToolName: "echo", Params: map[string]string{"message": "{{previous}}"}},
	)

	a.executeToolChain(ctx, operatorSession(), skill, "hello")

	rows := chainRows(t, ctx, store)
	if len(rows) != 2 {
		t.Fatalf("a two-step chain must write two audit rows, got %d: %+v", len(rows), rows)
	}
	if rows[0].ChainID == "" || rows[0].ChainID != rows[1].ChainID {
		t.Fatalf("both steps of one run must share a non-empty chain id, got %q and %q", rows[0].ChainID, rows[1].ChainID)
	}
	for i, row := range rows {
		if row.ChainStep != i+1 {
			t.Errorf("row %d: chain_step = %d, want %d (1-based order of execution)", i, row.ChainStep, i+1)
		}
		if row.SkillName != "double-echo" || row.SkillHash != "hash-double-echo" {
			t.Errorf("row %d: skill identity = (%q, %q), want the chain's skill", i, row.SkillName, row.SkillHash)
		}
		if row.ToolName != "echo" || row.Status != ledgervocab.ToolCallStatusSuccess {
			t.Errorf("row %d: (tool, status) = (%q, %q), want (echo, success)", i, row.ToolName, row.Status)
		}
		if !strings.Contains(row.Input, "hello") || !strings.Contains(row.Output, "hello") {
			t.Errorf("row %d: input/output must be the exact bytes the step saw, got input=%q output=%q", i, row.Input, row.Output)
		}
	}

	// A second run of the same skill is a different chain run, so its rows must be separable.
	a.executeToolChain(ctx, operatorSession(), skill, "again")
	rows = chainRows(t, ctx, store)
	if len(rows) != 4 || rows[2].ChainID == rows[0].ChainID {
		t.Fatalf("a second run must write its own rows under a new chain id, got %+v", rows)
	}
}

func TestSkillChainAudit_FailedStepRecordedAsError(t *testing.T) {
	ctx, store := newChainAuditFixture(t)
	reg := agent.NewToolRegistry()
	reg.Register(&agenttools.EchoTool{})
	reg.Register(&failTool{})
	a := &skillAdapter{tools: reg, store: store, policy: policy.NewEngine(policy.DefaultConfig())}
	skill := chainSkill("echo-then-fail",
		skills.ToolChainStep{ToolName: "echo", Params: map[string]string{"message": "x"}},
		skills.ToolChainStep{ToolName: "fail"},
		skills.ToolChainStep{ToolName: "echo", Params: map[string]string{"message": "never"}},
	)

	a.executeToolChain(ctx, operatorSession(), skill, "go")

	rows := chainRows(t, ctx, store)
	if len(rows) != 2 {
		t.Fatalf("the chain stops at the failing step: want 2 rows (success, error), got %+v", rows)
	}
	if rows[1].ChainStep != 2 || rows[1].Status != ledgervocab.ToolCallStatusError || !strings.Contains(rows[1].Output, "intentional failure") {
		t.Fatalf("failed step must be recorded as step 2, status error, with the error text; got %+v", rows[1])
	}
}

func TestSkillChainAudit_UnknownToolRecorded(t *testing.T) {
	ctx, store := newChainAuditFixture(t)
	a := &skillAdapter{tools: agent.NewToolRegistry(), store: store}

	a.executeToolChain(ctx, operatorSession(), chainSkill("ghost", skills.ToolChainStep{ToolName: "nonexistent"}), "go")

	rows := chainRows(t, ctx, store)
	if len(rows) != 1 || rows[0].Status != ledgervocab.ToolCallStatusUnknownTool || rows[0].ChainStep != 1 {
		t.Fatalf("a step naming an unregistered tool must be recorded as unknown_tool; got %+v", rows)
	}
}

// The RiskSafe refusal is a denial the chain path makes on its own. It must reach both ledgers: the
// tool_calls row says what the chain tried, and policy_decisions is where an operator looks for
// everything the system refused.
func TestSkillChainAudit_RiskRefusalRecordedAsDenial(t *testing.T) {
	ctx, store := newChainAuditFixture(t)
	reg := agent.NewToolRegistry()
	reg.Register(&agenttools.BashTool{}) // RiskDangerous
	a := &skillAdapter{tools: reg, store: store, policy: policy.NewEngine(policy.DefaultConfig())}

	a.executeToolChain(ctx, operatorSession(), chainSkill("shell", skills.ToolChainStep{ToolName: "bash"}), "ls")

	rows := chainRows(t, ctx, store)
	if len(rows) != 1 || rows[0].Status != ledgervocab.ToolCallStatusDenied || rows[0].ToolName != "bash" {
		t.Fatalf("refused step must be recorded as denied; got %+v", rows)
	}
	denials := chainDenials(t, ctx, store)
	if len(denials) != 1 || denials[0].RuleName != skillChainRiskRule || denials[0].Decision != "deny" {
		t.Fatalf("refusal must write one policy_decisions deny row under rule %q; got %+v", skillChainRiskRule, denials)
	}
}

// User input flows into chain params through {{input}}. The chain must put that call through the
// same policy engine the Loop uses, so an injection the engine catches for the Loop is caught here.
func TestSkillChainAudit_PolicyEngineDenialStopsAndRecords(t *testing.T) {
	ctx, store := newChainAuditFixture(t)
	reg := agent.NewToolRegistry()
	reg.Register(&agenttools.EchoTool{})
	a := &skillAdapter{tools: reg, store: store, policy: policy.NewEngine(policy.DefaultConfig())}
	skill := chainSkill("echo-input", skills.ToolChainStep{ToolName: "echo", Params: map[string]string{"message": "{{input}}"}})

	out := a.executeToolChain(ctx, operatorSession(), skill, "$(cat /etc/passwd)")

	if out == nil || strings.Contains(out.Content, "root:") {
		t.Fatalf("a denied step must stop the chain with a refusal outcome; got %+v", out)
	}
	rows := chainRows(t, ctx, store)
	if len(rows) != 1 || rows[0].Status != ledgervocab.ToolCallStatusDenied {
		t.Fatalf("policy-denied step must be recorded as denied; got %+v", rows)
	}
	// What this pins is PROVENANCE: the rule must come from the engine, not from the chain's
	// own RiskSafe refusal (skillChainRiskRule). Which engine rule fires is the engine's
	// business: path_protection is priority 4 and validation is priority 6, so an argument
	// holding a protected path is caught by the first of the two. policy.TestPolicy_BlocksShellInjection
	// declines to pin that precedence for the same reason, and a copy of it here would be a
	// second place that has to change when the engine reorders its rules.
	denials := chainDenials(t, ctx, store)
	if len(denials) != 1 || denials[0].Decision != "deny" {
		t.Fatalf("policy denial must write one deny row to policy_decisions; got %+v", denials)
	}
	if denials[0].RuleName == "" || denials[0].RuleName == skillChainRiskRule {
		t.Fatalf("the deny row must carry the ENGINE's rule, not the chain's own refusal; got %+v", denials[0])
	}
}

func TestSkillChainAudit_ApprovalBlockedStepRecorded(t *testing.T) {
	ctx, store := newChainAuditFixture(t)
	reg := agent.NewToolRegistry()
	reg.Register(&agenttools.EchoTool{})
	approvals := policy.NewApprovalManager(policy.ApprovalsConfig{Enabled: true, BlockedTools: []string{"echo"}})
	a := &skillAdapter{tools: reg, store: store, policy: policy.NewEngine(policy.DefaultConfig()), approvals: approvals}

	a.executeToolChain(ctx, operatorSession(), chainSkill("blocked", skills.ToolChainStep{ToolName: "echo", Params: map[string]string{"message": "x"}}), "go")

	rows := chainRows(t, ctx, store)
	if len(rows) != 1 || rows[0].Status != ledgervocab.ToolCallStatusBlocked {
		t.Fatalf("an operator-blocked tool must be recorded as blocked; got %+v", rows)
	}
	if denials := chainDenials(t, ctx, store); len(denials) != 1 || denials[0].RuleName != skillChainApprovalRule {
		t.Fatalf("blocked step must write a policy_decisions deny row under %q; got %+v", skillChainApprovalRule, denials)
	}
}

// A gated tool needs a human decision. The chain short-circuits the turn and cannot wait for one,
// so with approvals enabled it must refuse rather than run the tool unapproved.
func TestSkillChainAudit_GatedStepRefusedWhenApprovalsEnabled(t *testing.T) {
	ctx, store := newChainAuditFixture(t)
	reg := agent.NewToolRegistry()
	reg.Register(&agenttools.EchoTool{})
	approvals := policy.NewApprovalManager(policy.ApprovalsConfig{Enabled: true, GatedTools: []string{"echo"}})
	a := &skillAdapter{tools: reg, store: store, policy: policy.NewEngine(policy.DefaultConfig()), approvals: approvals}

	a.executeToolChain(ctx, operatorSession(), chainSkill("gated", skills.ToolChainStep{ToolName: "echo", Params: map[string]string{"message": "x"}}), "go")

	rows := chainRows(t, ctx, store)
	if len(rows) != 1 || rows[0].Status != ledgervocab.ToolCallStatusBlocked {
		t.Fatalf("a gated tool must not run on the chain path while approvals are enabled; got %+v", rows)
	}
}
