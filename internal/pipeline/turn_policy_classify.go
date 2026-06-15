// Code organization: part of package pipeline, split from turn_policy.go (~500-line cap).
package pipeline

import "strings"

func looksLikeToolDemonstrationTurn(lower string) bool {
	if strings.TrimSpace(lower) == "" {
		return false
	}
	if !containsAnyMarker(lower, []string{"tool", "tools", "skill", "skills"}) {
		return false
	}
	return containsAnyMarker(lower, []string{
		"pick one", "choose one", "select one", "use one", "use it",
		"pick a", "choose a", "select a", "at random", "random",
	})
}

func looksLikePublicWebReadTurn(content string) bool {
	return IsFreshExternalInfoRequest(content)
}

// looksLikeSubagentDelegationTask detects a turn whose explicit intent is to
// hand work to a sub-agent (delegate/orchestrate). High precision: an explicit
// sub-agent reference is the primary signal; "delegate"/"orchestrate" paired
// with an agent/roster reference is the secondary signal. Generic "agent"
// mentions without a delegation verb do not qualify.
func looksLikeSubagentDelegationTask(lower string) bool {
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

// containsExplicitURL reports whether the turn carries a literal URL — the
// unambiguous web-read signal that the scheduling-vs-web tie-break must never
// override (mirrors the URL fast-path in IsFreshExternalInfoRequest).
func containsExplicitURL(lower string) bool {
	return strings.Contains(lower, "http://") ||
		strings.Contains(lower, "https://") ||
		strings.Contains(lower, "www.")
}

func looksLikeSchedulingTask(lower string) bool {
	if isContextSettingOnlyTurn(lower) {
		return false
	}
	if isSchedulerInventoryRequest(lower) {
		return true
	}
	directMarkers := []string{
		"schedule ", "reminder",
		"quiet ticker", "ticker", "runs every",
	}
	if containsAnyMarker(lower, directMarkers) {
		return true
	}
	if strings.Contains(lower, "cron job") {
		return true
	}
	return strings.Contains(lower, "cron") && containsAnyMarker(lower, []string{
		"create", "set up", "setup", "add", "delete", "remove", "list", "run ",
	})
}

func isContextSettingOnlyTurn(lower string) bool {
	lower = strings.ToLower(strings.TrimSpace(lower))
	if lower == "" {
		return false
	}
	hasContextDefinition := containsAnyMarker(lower, []string{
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
	return containsAnyMarker(lower, []string{
		"reply only",
		"respond only",
		"answer only",
		"reply with only",
		"respond with only",
		"acknowledge",
		"say noted",
	})
}

func directExecutionPolicyReason(requireArtifactWrite, requiresInspection, requiresAnalysisAuthoring bool) string {
	switch {
	case requiresAnalysisAuthoring:
		return "inspection-backed report authoring should stay on a focused analysis+authoring envelope"
	case requireArtifactWrite:
		return "direct artifact authoring should stay on a focused execution envelope"
	case requiresInspection:
		return "direct filesystem inspection should stay on a focused inspection envelope"
	default:
		return "simple direct task should stay on a focused execution envelope"
	}
}

func requiresExplicitAuthorityMutation(content string) bool {
	lower := strings.ToLower(content)
	persistenceMarkers := []string{
		"ingest", "record", "store", "save", "capture", "persist", "promote", "register",
	}
	authorityTargetMarkers := []string{
		"canonical memory",
		"semantic memory",
		"policy store",
		"instruction registry",
		"skill registry",
		"authority layer",
		"knowledge base",
	}
	return containsAnyMarker(lower, persistenceMarkers) && containsAnyMarker(lower, authorityTargetMarkers)
}
