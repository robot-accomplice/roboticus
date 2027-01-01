// Code organization: part of package daemon, split from daemon_adapters_skill.go by responsibility to honor the ~500-line cap.
package daemon

import (
	"context"
	"fmt"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agent/policy"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/ledgervocab"
	"roboticus/internal/session"
)

// Rule names the skill tool-chain path writes to policy_decisions for refusals it makes itself.
// Policy-engine denials keep the engine's own rule name.
const (
	// skillChainRiskRule: the chain refuses any tool above RiskSafe (see checkChainStep).
	skillChainRiskRule = "skill_chain_requires_policy_review"
	// skillChainApprovalRule: the approval manager blocked the tool, or gated it while approvals are
	// enabled. The chain cannot hold the turn for a human decision, so a gated tool is refused.
	skillChainApprovalRule = "skill_chain_approval"
)

// checkChainStep decides whether one chain step may run. It returns nil to allow it, or the denial
// and the tool_calls status to record.
//
// Order matters and mirrors the Loop: the policy engine first, then the approval manager. The
// RiskSafe refusal comes before both. It stays because two gaps remain on this path (KOP-200):
//   - It cannot wait for, or yield to, an operator approval: it short-circuits the turn.
//   - The chain manifest is model-writable via compose-skill and hot-reloaded.
//
// So a risky tool would get a policy check but no human gate. Until approvals can suspend a chain,
// only RiskSafe tools run here.
func (a *skillAdapter) checkChainStep(sess *session.Session, tool agenttools.Tool, params string) (*policy.DecisionResult, string) {
	if tool.Risk() > agenttools.RiskSafe {
		return &policy.DecisionResult{
			Rule: skillChainRiskRule,
			Reason: fmt.Sprintf("%s tool %q requires policy review, which the skill tool-chain path cannot perform",
				tool.Risk().String(), tool.Name()),
		}, ledgervocab.ToolCallStatusDenied
	}
	if a.policy != nil {
		decision := a.policy.EvaluateWithTools(&policy.ToolCallRequest{
			ToolName:      tool.Name(),
			Arguments:     params,
			Authority:     sess.Authority,
			SecurityClaim: sess.SecurityClaim,
		}, a.tools)
		if decision.Denied() {
			return &decision, ledgervocab.ToolCallStatusDenied
		}
	}
	if a.approvals == nil {
		return nil, ""
	}
	classification, matchedRule := a.approvals.ClassifyCall(tool.Name(), params, tool)
	switch classification {
	case policy.ToolBlocked:
		return &policy.DecisionResult{
			Rule:   skillChainApprovalRule,
			Reason: approvalReason("blocked by the approval policy", matchedRule),
		}, ledgervocab.ToolCallStatusBlocked
	case policy.ToolGated:
		if a.approvals.Enabled() {
			return &policy.DecisionResult{
				Rule:   skillChainApprovalRule,
				Reason: approvalReason("needs operator approval, which the skill tool-chain path cannot wait for", matchedRule),
			}, ledgervocab.ToolCallStatusBlocked
		}
		// Same as the Loop: a gated tool with approvals disabled runs, with a warning.
		log.Warn().Str("tool", tool.Name()).Str("matched_rule", matchedRule).
			Msg("skill tool chain ran a gated tool because approvals are disabled")
	}
	return nil, ""
}

func approvalReason(reason, matchedRule string) string {
	if matchedRule == "" {
		return reason
	}
	return fmt.Sprintf("%s (rule %q)", reason, matchedRule)
}

// chainRun records the steps of one run of a skill's tool chain. Every step writes a tool_calls
// row, whatever its outcome; a refusal also writes a policy_decisions deny row.
//
// Audit write failures are logged and swallowed, as in the Loop: the step's outcome is already
// decided and returned, and losing its row must not also fail the turn.
type chainRun struct {
	store     *db.Store
	turnID    string
	id        string
	skillName string
	skillHash string
}

func (a *skillAdapter) newChainRun(ctx context.Context, skillName, skillHash string) *chainRun {
	run := &chainRun{
		store:     a.store,
		turnID:    core.TurnIDFromCtx(ctx),
		id:        db.NewID(),
		skillName: skillName,
		skillHash: skillHash,
	}
	if run.store != nil && run.turnID == "" {
		// tool_calls.turn_id is NOT NULL and references turns: without a turn there is no row to
		// write. Say so once per run, so a missing trail is visible rather than silent.
		log.Warn().Str("skill", skillName).Str("chain_id", run.id).
			Msg("skill tool chain has no turn id in context; its steps will not be recorded")
	}
	return run
}

func (r *chainRun) recordStep(ctx context.Context, step int, toolName, input, output, status string, durationMs int64) {
	if r.store == nil || r.turnID == "" {
		return
	}
	err := db.NewToolsRepository(r.store).Record(ctx, db.ToolCallRow{
		ID:         fmt.Sprintf("%s:chain:%s:%d", r.turnID, r.id, step),
		TurnID:     r.turnID,
		ToolName:   toolName,
		Input:      input,
		Output:     output,
		SkillName:  r.skillName,
		SkillHash:  r.skillHash,
		ChainID:    r.id,
		ChainStep:  step,
		Status:     status,
		DurationMs: durationMs,
	})
	if err != nil {
		log.Warn().Err(err).Str("skill", r.skillName).Str("chain_id", r.id).Int("step", step).
			Str("tool", toolName).Str("status", status).Msg("failed to record skill tool chain step")
	}
}

func (r *chainRun) recordDenial(ctx context.Context, toolName string, decision policy.DecisionResult) {
	if r.store == nil || r.turnID == "" {
		return
	}
	err := db.NewPolicyRepository(r.store).RecordDecision(ctx, r.turnID, toolName, "deny", decision.Rule, decision.Reason)
	if err != nil {
		log.Warn().Err(err).Str("skill", r.skillName).Str("chain_id", r.id).Str("tool", toolName).
			Msg("failed to persist skill tool chain policy decision")
	}
}
