// Code organization: part of package daemon, split from daemon_build.go by responsibility to honor
// the ~500-line cap.
package daemon

import (
	"kopos/internal/agent/policy"
	"kopos/internal/core"
)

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
