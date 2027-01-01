// Code organization: part of package daemon, split from daemon_build.go by responsibility to honor
// the ~500-line cap.
package daemon

import (
	"roboticus/internal/agent/policy"
	"roboticus/internal/core"
)

// approvalsConfig copies the operator's [approvals] section from the config type to the policy type.
// Every approval manager that can gate a turn with an operator present builds its config here, so a
// new setting cannot reach one manager and miss another (KOP-391 missed the local runtime).
func approvalsConfig(cfg *core.Config) policy.ApprovalsConfig {
	a := cfg.Approvals
	return policy.ApprovalsConfig{
		Enabled:             a.Enabled,
		GatedTools:          effectiveGatedTools(cfg),
		BlockedTools:        a.BlockedTools,
		TimeoutSeconds:      a.TimeoutSeconds,
		Rules:               approvalRules(a.Rules),
		Approvers:           a.Approvers,
		SpendThreshold:      a.SpendThreshold,
		RequireConfirmation: a.RequireConfirmation,
	}
}

// approvalRules copies the operator's [[approvals.rules]] from the config type to the policy type.
//
// The two types are deliberately separate: policy must not import core (core loads config, and the
// agent must not depend on how config is loaded), so one mirrors the other and the daemon, which
// already knows both, maps between them. The mapping is a straight field copy with no defaulting:
// core.validateApprovalRules has already refused anything malformed, and inventing a default here
// would silently rewrite what the operator wrote.
func approvalRules(rules []core.ApprovalRule) []policy.ApprovalRule {
	if len(rules) == 0 {
		return nil
	}
	out := make([]policy.ApprovalRule, 0, len(rules))
	for _, r := range rules {
		out = append(out, policy.ApprovalRule{
			Name:    r.Name,
			Tool:    r.Tool,
			Field:   r.Field,
			Pattern: r.Pattern,
			Action:  r.Action,
		})
	}
	return out
}
