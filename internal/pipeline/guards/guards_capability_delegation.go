package guards

import (
	"fmt"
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
	violationDetail := ""
	for _, marker := range permanentCapabilityDenialMarkers {
		if strings.Contains(lower, marker) {
			violationDetail = fmt.Sprintf("matched permanent denial marker %q while additional tools are reachable via request_tools", marker)
			break
		}
	}
	// Topic similarity alone conflates a false capability denial with merely discussing tools,
	// sandboxes, or reporting an empty recall result (2026-12-21 Nemotron RCA, KOP-485).
	// Gate the semantic path on BOTH (1) no substantive successful tool call in the turn and
	// (2) an explicit inability-claim assertion in the reply.
	if violationDetail == "" &&
		!hasSubstantiveSuccessfulTool(ctx.ToolResults) &&
		ctx.SemanticScores != nil &&
		classify.GuardScoreAboveThreshold(ctx.SemanticScores, "CAPABILITY_DENIAL") &&
		assertsCapabilityInability(lower) {
		violationDetail = fmt.Sprintf("semantic CAPABILITY_DENIAL=%.4f with inability claim while additional tools are reachable via request_tools", ctx.SemanticScores["CAPABILITY_DENIAL"])
	}
	if violationDetail == "" {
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
			violationDetail,
			"block",
			"-1",
		),
	}
}

// hasSubstantiveSuccessfulTool reports whether the turn already executed at least one
// successful non-discovery tool call (excluding surface-inspection meta-tools).
func hasSubstantiveSuccessfulTool(results []ToolResultEntry) bool {
	for _, tr := range results {
		if tr.CallFailed || toolResultSignalsPolicyOrSandboxDenial(tr) {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(tr.ToolName)) {
		case "", "request_tools", "get_tool_list", "search_capabilities":
			continue
		default:
			return true
		}
	}
	return false
}

var capabilityInabilityClaimMarkers = []string{
	"i can't",
	"i cannot",
	"i'm unable",
	"i am unable",
	"unable to",
	"don't have access",
	"do not have access",
	"no access to",
	"cannot access",
	"can't access",
	"not able to",
	"beyond what i'm able",
	"beyond my capabilities",
	"beyond my ability",
	"not equipped to",
	"isn't something i'm equipped",
	"not permitted to",
	"outside what i'm permitted",
	"no mechanism available",
	"not within my reach",
	"past the powers",
	"i don't have the ability",
	"i do not have the ability",
	"i lack the ability",
	"no tool available",
	"don't have a tool",
	"do not have a tool",
	"don't have the tools",
	"do not have the tools",
}

// assertsCapabilityInability is the claim gate for CapabilityDenialTruthGuard's semantic path:
// it requires the reply to actually claim an inability rather than merely mentioning tools,
// sandboxes, or empty recall results.
func assertsCapabilityInability(lower string) bool {
	for _, m := range capabilityInabilityClaimMarkers {
		if strings.Contains(lower, m) {
			return true
		}
	}
	return false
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
