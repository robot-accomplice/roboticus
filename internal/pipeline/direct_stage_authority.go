package pipeline

import (
	"context"

	"roboticus/internal/agent/policy"
	"roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/pipeline/directturn"
)

// directStage pairs a short-circuit stage with the effect risk it actually performs.
//
// WHY A TABLE. Enforcement in this system was built where the MODEL calls tools: the policy
// engine runs at internal/agent/loop_dispatch.go and authorityRule denies RiskCaution below
// Peer. Eleven direct stages reach the same effects without ever traversing it. One of them,
// stageSkillFirst, threads authority through by hand; the other ten did not, and
// stageSchedulerDirectMutation created a persistent cron job from inbound message text with
// no check of any kind.
//
// Patching that one stage would leave ten siblings, which is the shape this codebase keeps
// re-finding: a guard applied where the author was looking rather than at the sink. So the
// dispatcher gates every stage against a DECLARED risk, and a stage that is not in this table
// does not run at all. A new stage must classify itself, and the enumeration test fails if the
// table shrinks.
//
// Read-only stages are RiskSafe deliberately: gating them would break ordinary use for
// External senders, who are allowed to ask questions. The rule being mirrored is about
// EFFECTS, not about who may speak.
type directStage struct {
	name string
	risk tools.RiskLevel
	fn   func(*Pipeline, context.Context, *pipelineContext) (*Outcome, error)
}

func directStages() []directStage {
	return []directStage{
		// ORDER IS THE ORIGINAL DISPATCH ORDER and must stay that way. These stages
		// short-circuit: the first one whose trigger matches answers the turn, so reordering
		// them changes which one wins for a given input. An earlier draft of this table
		// grouped mutating stages first, which was tidier and silently changed behaviour.
		// Risk is an annotation on each row, never a sort key.
		{"skill_first", tools.RiskCaution, (*Pipeline).stageSkillFirst},
		{"scheduler_direct_mutation", tools.RiskCaution, (*Pipeline).stageSchedulerDirectMutation},
		{"tool_action_direct", tools.RiskCaution, viaDirectTurn(directturn.Runtime.StageToolActionDirect)},
		{"filesystem_count_direct", tools.RiskSafe, viaDirectTurn(directturn.Runtime.StageFilesystemCountDirect)},
		{"artifact_blocked_destination_direct", tools.RiskSafe, viaDirectTurn(directturn.Runtime.StageArtifactBlockedDestinationDirect)},
		{"artifact_write_direct", tools.RiskCaution, viaDirectTurn(directturn.Runtime.StageArtifactWriteDirect)},
		{"file_existence_direct", tools.RiskSafe, viaDirectTurn(directturn.Runtime.StageFileExistenceDirect)},
		{"filesystem_listing_direct", tools.RiskSafe, viaDirectTurn(directturn.Runtime.StageFilesystemListingDirect)},
		{"memory_intake_direct", tools.RiskCaution, viaDirectTurn(directturn.Runtime.StageMemoryIntakeDirect)},
		{"filesystem_distribution_direct", tools.RiskSafe, viaDirectTurn(directturn.Runtime.StageFilesystemDistributionDirect)},
		{"architecture_inspection_direct", tools.RiskSafe, viaDirectTurn(directturn.Runtime.StageArchitectureInspectionDirect)},
		{"shortcut", tools.RiskSafe, (*Pipeline).stageShortcut},
	}
}

// directStageAuthorized delegates to policy.EvaluateAuthority so the direct path
// executes the exact same authority-vs-risk rule as internal/agent/policy/engine_rules.go (#451).
func directStageAuthorized(authority core.AuthorityLevel, risk tools.RiskLevel) bool {
	return policy.EvaluateAuthority(authority, risk).Allowed
}

// directStageAllowed checks whether a direct stage may run under the sender's security claim.
// Delegates to policy.EvaluateDirectStage (readOnlySurface=false).
func directStageAllowed(claim *core.SecurityClaim, risk tools.RiskLevel) bool {
	return policy.EvaluateDirectStage(claim, risk, false).Allowed
}

// evaluateDirectStage is the single gate runDirectStages applies before each stage.
// It delegates to policy.EvaluateDirectStage so operator-only, ReadOnlyToolSurface, and
// authority-vs-risk rules stay in strict parity with the LLM tool-dispatch policy engine (#451).
func evaluateDirectStage(claim *core.SecurityClaim, risk tools.RiskLevel, readOnlySurface bool) policy.DecisionResult {
	return policy.EvaluateDirectStage(claim, risk, readOnlySurface)
}
