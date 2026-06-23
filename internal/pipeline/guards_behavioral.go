package pipeline

import (
	"strings"
)

// --- CodeAuditEvidenceOrderGuard ---

// CodeAuditEvidenceOrderGuard retries code-audit advice that starts from
// repository/tooling metadata instead of implementation evidence.
type CodeAuditEvidenceOrderGuard struct{}

func (g *CodeAuditEvidenceOrderGuard) Name() string { return "code_audit_evidence_order" }
func (g *CodeAuditEvidenceOrderGuard) Check(content string) GuardResult {
	return GuardResult{Passed: true}
}
func (g *CodeAuditEvidenceOrderGuard) CheckWithContext(content string, ctx *GuardContext) GuardResult {
	if ctx == nil {
		return GuardResult{Passed: true}
	}
	prompt := strings.ToLower(ctx.UserPrompt)
	if !containsAnyMarker(prompt, []string{"code audit", "audit the code", "review the code", "implementation audit"}) {
		return GuardResult{Passed: true}
	}
	lower := strings.ToLower(content)
	if !startsWithSecondaryAuditTarget(lower) {
		return GuardResult{Passed: true}
	}
	if containsAnyMarker(lower, []string{"internal", "cmd", "docs", "scripts", "testutil", "source", "tests", "configuration"}) {
		return GuardResult{Passed: true}
	}
	return GuardResult{
		Passed: false,
		Retry:  true,
		Reason: "code audit advice prioritized secondary repository/tooling/generated state over source, documentation, tests, or configuration",
	}
}

func startsWithSecondaryAuditTarget(lower string) bool {
	secondaryTargets := []string{
		"inspect the `.git", "inspect `.git", "start with `.git", "begin with `.git",
		"inspect the .git", "inspect .git", "start with .git", "begin with .git",
		"would inspect the `.git", "would inspect `.git", "would inspect the .git", "would inspect .git",
		"i'd inspect the `.git", "i would inspect the `.git", "i'd inspect .git", "i would inspect .git",
		"version control history", "version-control history",
		"inspect the `.github", "inspect `.github", "would inspect `.github", "i would inspect `.github",
		"inspect the `.cursor", "inspect `.cursor", "would inspect `.cursor", "i would inspect `.cursor",
		"inspect the `.serena", "inspect `.serena", "would inspect `.serena", "i would inspect `.serena",
		"inspect the `.claude", "inspect `.claude", "would inspect `.claude", "i would inspect `.claude",
		"inspect the `.playwright", "inspect `.playwright", "would inspect `.playwright", "i would inspect `.playwright",
		"inspect the `.pla", "inspect `.pla", "would inspect `.pla", "i would inspect `.pla",
		"inspect the `.play", "inspect `.play", "would inspect `.play", "i would inspect `.play",
		"inspect hidden", "would inspect hidden", "hidden directory", "hidden tool",
		"inspect generated", "would inspect generated", "generated artifacts",
		"inspect cache", "would inspect cache", "inspect tmp", "would inspect tmp",
	}
	return containsAnyMarker(lower, secondaryTargets)
}

func returnToPriorTopicPrompt(prompt string) bool {
	lower := strings.ToLower(prompt)
	return containsAnyMarker(lower, []string{
		"return to",
		"back to",
		"narrowed topic",
		"what did we narrow",
		"restate the narrowed",
		"resume",
	})
}

func dedupeStringsPreserveOrder(values []string) []string {
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			continue
		}
		key := strings.ToLower(trimmed)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, trimmed)
	}
	return out
}

// --- SubagentClaimGuard ---

// SubagentClaimGuard detects responses that narrate delegation instead of
// responding directly. If the model says "let me delegate" but no subagent
// task actually completed, the response is rejected for retry.
type SubagentClaimGuard struct{}

func (g *SubagentClaimGuard) Name() string { return "subagent_claim" }
func (g *SubagentClaimGuard) Check(content string) GuardResult {
	return GuardResult{Passed: true}
}
func (g *SubagentClaimGuard) CheckWithContext(content string, ctx *GuardContext) GuardResult {
	if ctx == nil {
		return GuardResult{Passed: true}
	}
	prov := ctx.DelegationProvenance
	if prov.SubagentTaskStarted && prov.SubagentTaskCompleted && prov.SubagentResultAttached {
		return GuardResult{Passed: true}
	}
	lower := strings.ToLower(content)

	markers := []string{
		"let me delegate", "delegating to", "i have a specialist",
		"passing this to", "routing to my", "subagent-generated",
		"my specialist will", "handing off to",
		"i'll delegate", "i will delegate", "delegate the task",
		"delegate this to", "let me hand this off",
		"came directly from the running subagent",
		"standing by for tasking",
	}

	// Short-turn exemption: if content is under 100 chars and contains
	// no delegation markers or subagent names, skip (Rust parity).
	if len(content) < 100 {
		hasMarker := false
		for _, m := range markers {
			if strings.Contains(lower, m) {
				hasMarker = true
				break
			}
		}
		if !hasMarker {
			hasSubagentName := false
			for _, name := range ctx.SubagentNames {
				if strings.Contains(lower, strings.ToLower(name)) {
					hasSubagentName = true
					break
				}
			}
			if !hasSubagentName {
				return GuardResult{Passed: true}
			}
		}
	}

	for _, m := range markers {
		if strings.Contains(lower, m) {
			return GuardResult{
				Passed: false, Retry: true,
				Reason: "narrated delegation without completing subagent lifecycle",
			}
		}
	}
	return GuardResult{Passed: true}
}
