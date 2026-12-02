package turntext

import "strings"

func LooksLikePublicWebReadTurn(content string, leansLiveWeb bool) bool {
	return leansLiveWeb || HasExplicitWebURL(content)
}

// LooksLikeSubagentDelegationTask detects a turn whose explicit intent is to
// hand work to a sub-agent (delegate/orchestrate). High precision: an explicit
// sub-agent reference is the primary signal; "delegate"/"orchestrate" paired
// with an agent/roster reference is the secondary signal. Generic "agent"
// mentions without a delegation verb do not qualify.
//
// KOP-428 P2a keeps this predicate. Unlike the predicates deleted in this
// change, it WIDENS the tool surface: ToolProfileFocusedDelegation is the only
// profile that admits the orchestration tools. The planner does not mark an
// explicitly-worded delegation turn as delegation (measured: planned_action =
// execute_directly), so deleting the predicate strips orchestration tools from
// the turn that needs them. Removal waits for a trained delegation head.
func LooksLikeSubagentDelegationTask(lower string) bool {
	if strings.TrimSpace(lower) == "" {
		return false
	}
	// Substring (not word-boundary) matching so plurals/variants register:
	// "sub-agents", "subagents". An explicit sub-agent reference is decisive.
	if strings.Contains(lower, "subagent") ||
		strings.Contains(lower, "sub-agent") ||
		strings.Contains(lower, "sub agent") {
		return true
	}
	hasDelegationVerb := strings.Contains(lower, "delegate") ||
		strings.Contains(lower, "delegation") ||
		strings.Contains(lower, "orchestrate")
	hasAgentRef := strings.Contains(lower, "agent") ||
		strings.Contains(lower, "roster") ||
		strings.Contains(lower, "specialist")
	return hasDelegationVerb && hasAgentRef
}

func IsContextSettingOnlyTurn(lower string) bool {
	lower = strings.ToLower(strings.TrimSpace(lower))
	if lower == "" {
		return false
	}
	hasContextDefinition := ContainsAnyMarker(lower, []string{
		"for the rest of this session",
		"from now on",
		"going forward",
		"when i say",
		"when i mention",
		"means ",
		"refer to",
		"call this",
		"call it",
	})
	if !hasContextDefinition {
		return false
	}
	return ContainsAnyMarker(lower, []string{
		"reply only",
		"respond only",
		"answer only",
		"reply with only",
		"respond with only",
		"acknowledge",
		"say noted",
	})
}
