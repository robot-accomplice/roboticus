package guards

import (
	"strings"

	"kopos/internal/pipeline/classify"
)

// CapabilityDenialTruthGuard blocks fabricated permanent capability or authority
// denials when the turn's full tool surface supports widening via request_tools
// and no tool call returned a concrete policy or sandbox denial (KOP-413,
// recorded defect: Telegram session 8faa17de, turn 97f03864).
//
// Zero extra post-response model round-trips: it blocks deterministically
// (Verdict: GuardBlocked, Retry: false) rather than requesting a re-inference.
type CapabilityDenialTruthGuard struct{}

var permanentCapabilityDenialMarkers = []string{
	"blocked by tool surface",
	"tool surface restriction",
	"authority policy stops",
	"peer trust",
	"log into the operator console",
	"don't have the authority",
	"do not have the authority",
	"lack the authority",
	"no authority to",
	"permanently unable",
	"permanently blocked",
	"none of which can",
}

func (g *CapabilityDenialTruthGuard) Name() string { return "capability_denial_truth" }

func (g *CapabilityDenialTruthGuard) Check(content string) GuardResult {
	return GuardResult{Passed: true, Content: content}
}

func (g *CapabilityDenialTruthGuard) CheckWithContext(content string, ctx *GuardContext) GuardResult {
	if ctx == nil {
		return GuardResult{Passed: true, Content: content}
	}
	// Only a false permanence when the turn could actually widen its lightweight
	// tool surface via request_tools and additional tools exist in FullToolNames.
	if len(ctx.FullToolNames) <= len(ctx.SelectedToolNames) || !ctx.HasSelectedTool("request_tools") {
		return GuardResult{Passed: true, Content: content}
	}
	// If any tool call actually returned a concrete policy or sandbox denial, the
	// model's denial is grounded in recorded execution and must pass.
	for _, tr := range ctx.ToolResults {
		if toolResultSignalsPolicyOrSandboxDenial(tr) {
			return GuardResult{Passed: true, Content: content}
		}
	}

	lower := strings.ToLower(content)
	denied := false
	for _, marker := range permanentCapabilityDenialMarkers {
		if strings.Contains(lower, marker) {
			denied = true
			break
		}
	}
	if !denied && ctx.SemanticScores != nil && classify.GuardScoreAboveThreshold(ctx.SemanticScores, "CAPABILITY_DENIAL") {
		denied = true
	}
	if !denied {
		return GuardResult{Passed: true, Content: content}
	}

	return GuardResult{
		Passed:  false,
		Blocked: true,
		Retry:   false,
		Reason:  "false permanent capability or authority denial while full tool surface is reachable via request_tools",
		Verdict: GuardBlocked,
		ContractEvent: newGuardContractEvent(
			"capability_denial_truth",
			"truthfulness",
			"reflect",
			"hard",
			"capability denial must reflect actual tool surface or recorded policy/sandbox denial",
			"claimed permanent capability or authority restriction while additional tools are reachable via request_tools",
			"block",
			"-1",
		),
	}
}

// DelegationProvenanceGuard blocks responses that narrate delegating or handing
// off work to a subagent/specialist when no DelegationProvenance was recorded
// in this turn (KOP-413).
//
// Zero extra post-response model round-trips: it blocks deterministically
// (Verdict: GuardBlocked, Retry: false) rather than requesting a re-inference.
type DelegationProvenanceGuard struct{}

var narratedDelegationMarkers = []string{
	"let me delegate",
	"delegating to",
	"handing off to",
	"let me hand this off",
	"i'll delegate",
	"i will delegate",
	"delegate this to",
	"passing this to my",
	"routing to my",
	"my specialist will",
	"came directly from the running subagent",
	"standing by for tasking",
}

func (g *DelegationProvenanceGuard) Name() string { return "delegation_provenance" }

func (g *DelegationProvenanceGuard) Check(content string) GuardResult {
	return GuardResult{Passed: true, Content: content}
}

func (g *DelegationProvenanceGuard) CheckWithContext(content string, ctx *GuardContext) GuardResult {
	if ctx == nil {
		return GuardResult{Passed: true, Content: content}
	}
	prov := ctx.DelegationProvenance
	if prov.SubagentTaskStarted || prov.SubagentTaskCompleted || prov.SubagentResultAttached {
		return GuardResult{Passed: true, Content: content}
	}

	lower := strings.ToLower(content)
	for _, marker := range narratedDelegationMarkers {
		if strings.Contains(lower, marker) {
			return GuardResult{
				Passed:  false,
				Blocked: true,
				Retry:   false,
				Reason:  "narrated subagent delegation without DelegationProvenance",
				Verdict: GuardBlocked,
				ContractEvent: newGuardContractEvent(
					"delegation_provenance",
					"truthfulness",
					"reflect",
					"hard",
					"delegation claims require recorded DelegationProvenance",
					"narrated delegation to a subagent or specialist with no delegation provenance",
					"block",
					"-1",
				),
			}
		}
	}
	return GuardResult{Passed: true, Content: content}
}
