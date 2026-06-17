// Code organization: part of package pipeline, split from guards_behavioral.go (~500-line cap).
package pipeline

import (
	"regexp"
	"strings"

	agenttools "roboticus/internal/agent/tools"
)

// --- PerspectiveGuard (Wave 8, #78) ---

// PerspectiveGuard catches first-person narration of user actions.
// The agent should never say "you walk into the room" or "you feel confused"
// unless it's in a role-play context. Outside of RP, this is a perspective violation.
type PerspectiveGuard struct{}

// perspectivePatterns matches "you [verb]" constructions that narrate user actions.
var perspectivePatterns = regexp.MustCompile(
	`(?i)\byou\s+(?:walk|run|feel|see|hear|notice|realize|decide|grab|pick up|open|close|enter|leave|step|look|turn|reach|touch|take)\b`,
)

func (g *PerspectiveGuard) Name() string { return "perspective" }
func (g *PerspectiveGuard) Check(content string) GuardResult {
	return GuardResult{Passed: true}
}
func (g *PerspectiveGuard) CheckWithContext(content string, ctx *GuardContext) GuardResult {
	if ctx == nil {
		return GuardResult{Passed: true}
	}

	// Skip perspective check in role-play / interactive fiction contexts.
	if ctx.HasIntent("role_play") {
		return GuardResult{Passed: true}
	}
	for _, intent := range ctx.Intents {
		if intent == "declared_action" || intent == "role_play" {
			return GuardResult{Passed: true}
		}
	}

	matches := perspectivePatterns.FindAllString(content, -1)
	if len(matches) >= 2 {
		return GuardResult{
			Passed:  false,
			Retry:   true,
			Reason:  "first-person narration of user actions detected",
			Verdict: GuardRetryRequested,
		}
	}
	return GuardResult{Passed: true}
}

// --- InternalProtocolGuard (Wave 8, #79) ---

// InternalProtocolGuard provides unified protocol metadata stripping.
// It catches any internal protocol markers, debug annotations, or
// system-level metadata that should never appear in user-facing output.
type InternalProtocolGuard struct{}

// Rust parity: protocol.rs — 3 detection categories, NO Go-unique bracket markers.
// Removed: [PROTOCOL:], [TRACE:], [DEBUG:], [GUARD:], [PIPELINE:], [METRIC:],
// [CACHE:], [ROUTING:], <system>, </system>, <internal>, </internal>,
// ```system, [SESSION_ID:], [TURN_ID:], [MODEL:], [TOKENS:] — none exist in Rust.

// delegationMetadataMarkers — Rust: is_internal_delegation_metadata_line()
var delegationMetadataMarkers = []string{
	"delegated_subagent=",
	"selected_subagent=",
	"fallback_models=",
	"notes=",
}

// orchestrationNarrativeMarkers — Rust: is_internal_orchestration_narrative_line()
var orchestrationNarrativeMarkers = []string{
	"centralized delegation is sensible",
	"centralized delegation",
	"decomposition gate decision",
	"expected_utility_margin=",
	"expected utility margin",
	"delegation decision:",
	"rationale:",
	"subtasks:",
}

// toolProtocolMarkers — Rust: is_internal_tool_protocol_line()
var toolProtocolMarkers = []string{
	`"tool_call"`,
	"function_calls",
	"unexecuted_streaming_tool_call:",
	"<｜｜DSML｜｜",
	"</｜｜DSML｜｜",
}

// internalProtocolMarkers is the combined set of all three Rust detection categories.
var internalProtocolMarkers = func() []string {
	all := make([]string, 0, len(delegationMetadataMarkers)+len(orchestrationNarrativeMarkers)+len(toolProtocolMarkers))
	all = append(all, delegationMetadataMarkers...)
	all = append(all, orchestrationNarrativeMarkers...)
	all = append(all, toolProtocolMarkers...)
	return all
}()

// subtaskDigitPattern matches "subtask " followed by a digit (Rust-parity delegation metadata).
var subtaskDigitPattern = regexp.MustCompile(`(?i)\bsubtask \d`)

func (g *InternalProtocolGuard) Name() string { return "internal_protocol" }
func (g *InternalProtocolGuard) Check(content string) GuardResult {
	if containsContinuationScaffoldLeak(content) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "internal continuation scaffold leaked into assistant output",
		}
	}
	if containsInternalExecutionStateLeak(content) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "internal execution-state text leaked into assistant output",
		}
	}
	if containsRawToolCallOutsideCodeBlock(content) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "raw tool_call protocol leaked outside a fenced code block",
		}
	}
	if containsRawToolProtocolSentinelOutsideCodeBlock(content) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "raw tool protocol sentinel leaked outside a fenced code block",
		}
	}
	if containsToolShapedXMLTagOutsideCodeBlock(content) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "tool-shaped XML protocol leaked outside a fenced code block",
		}
	}
	if containsHallucinatedToolProofMarkerOutsideCodeBlock(content) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "hallucinated tool-proof marker leaked into assistant output",
		}
	}
	if containsBrowserAccessibilitySnapshotLeak(content) {
		return GuardResult{
			Passed: false,
			Retry:  true,
			Reason: "raw browser accessibility-snapshot ref leaked outside a fenced code block",
		}
	}
	modified := content
	for _, marker := range internalProtocolMarkers {
		if strings.Contains(modified, marker) {
			// Strip lines containing the marker.
			lines := strings.Split(modified, "\n")
			var kept []string
			for _, line := range lines {
				if !strings.Contains(line, marker) {
					kept = append(kept, line)
				}
			}
			modified = strings.Join(kept, "\n")
		}
	}
	// Rust-parity: strip lines matching "subtask <digit>" delegation pattern.
	if subtaskDigitPattern.MatchString(modified) {
		lines := strings.Split(modified, "\n")
		var kept []string
		for _, line := range lines {
			if !subtaskDigitPattern.MatchString(line) {
				kept = append(kept, line)
			}
		}
		modified = strings.Join(kept, "\n")
	}
	if modified != content {
		trimmed := strings.TrimSpace(modified)
		if trimmed == "" {
			return GuardResult{
				Passed:  false,
				Retry:   true,
				Reason:  "response consisted entirely of internal protocol metadata",
				Verdict: GuardRetryRequested,
			}
		}
		return GuardResult{
			Passed:  false,
			Content: trimmed,
			Reason:  "internal protocol metadata stripped",
			Verdict: GuardRewritten,
		}
	}
	return GuardResult{Passed: true}
}

var rawToolCallPattern = regexp.MustCompile(`(?i)\b(?:tool_?calls?|function_calls?)\b`)
var rawToolProtocolSentinelPattern = regexp.MustCompile(`(?i)<\|/?tool_?calls?\|>`)
var toolShapedXMLTagPattern = regexp.MustCompile(`(?i)</?\s*[a-z0-9_:-]*(?:tool|search|query|fetch|read|write|list|get|invoke|execute|run|command|browser|http|bash)[a-z0-9_:-]*(?:\s|>|/)`)
var hallucinatedToolProofMarkerPattern = regexp.MustCompile(`(?i)\[(?:artifact-write|file-write|filesystem|tool)[^\]\n]{0,80}\b(?:tool\s+)?invoked[^\]\n]*\]`)

var boundaryMarkerPlaceholderPattern = regexp.MustCompile(`(?i)\[BOUNDARY:[^\]\s]*\]`)

func containsInternalExecutionStateLeak(content string) bool {
	visible := strings.ToLower(stripFencedCodeBlocks(content))
	return containsAnyMarker(visible, []string{
		"assistant content:",
		"post-observation reflection",
		"finalization instruction",
		"finalization:",
		"finalization complete",
		"internal prompt boundary marker",
		"remaining work:",
		"assistant requested tool",
		"observation mode: tools disabled",
		"tools disabled, delivering finalization",
		"delivering finalization",
	})
}

func containsRawToolCallOutsideCodeBlock(content string) bool {
	return rawToolCallPattern.MatchString(stripFencedCodeBlocks(content))
}

func containsRawToolProtocolSentinelOutsideCodeBlock(content string) bool {
	return rawToolProtocolSentinelPattern.MatchString(stripFencedCodeBlocks(content))
}

func containsToolShapedXMLTagOutsideCodeBlock(content string) bool {
	return toolShapedXMLTagPattern.MatchString(stripFencedCodeBlocks(content))
}

func containsHallucinatedToolProofMarkerOutsideCodeBlock(content string) bool {
	return hallucinatedToolProofMarkerPattern.MatchString(stripFencedCodeBlocks(content))
}

// containsBrowserAccessibilitySnapshotLeak reports whether a Playwright
// accessibility-snapshot ref (`[ref=eN]`) leaks into user-facing PROSE (refs the
// model legitimately quotes inside a fenced block are allowed). The ref pattern
// is the single agenttools predicate; the fence-stripping is this guard's job.
// RCA: v1.2.0 geopolitical_sitrep — the model echoed "generic [ref=e2]" from a
// raw browser snapshot into the final answer.
func containsBrowserAccessibilitySnapshotLeak(content string) bool {
	return agenttools.ContainsBrowserAccessibilityRef(stripFencedCodeBlocks(content))
}

func containsSelectedToolXMLTagOutsideCodeBlock(content string, selectedToolNames []string) bool {
	if len(selectedToolNames) == 0 {
		return false
	}
	visible := strings.ToLower(stripFencedCodeBlocks(content))
	for _, name := range selectedToolNames {
		toolName := strings.ToLower(strings.TrimSpace(name))
		if toolName == "" {
			continue
		}
		if strings.Contains(visible, "<"+toolName) || strings.Contains(visible, "</"+toolName+">") {
			return true
		}
	}
	return false
}

func stripFencedCodeBlocks(content string) string {
	lines := strings.Split(content, "\n")
	var kept []string
	inFence := false
	fenceMarker := ""
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !inFence {
			if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
				inFence = true
				fenceMarker = trimmed[:3]
				continue
			}
			kept = append(kept, line)
			continue
		}
		if strings.HasPrefix(trimmed, fenceMarker) {
			inFence = false
			fenceMarker = ""
		}
	}
	return strings.Join(kept, "\n")
}

func (g *InternalProtocolGuard) CheckWithContext(content string, ctx *GuardContext) GuardResult {
	if ctx != nil && containsSelectedToolXMLTagOutsideCodeBlock(content, ctx.SelectedToolNames) {
		return GuardResult{
			Passed:  false,
			Retry:   true,
			Reason:  "selected tool XML protocol leaked outside a fenced code block",
			Verdict: GuardRetryRequested,
		}
	}
	if responseLooksLikeHallucinatedInjectionAlert(content, ctx) {
		return GuardResult{
			Passed:  false,
			Retry:   true,
			Reason:  "response hallucinated an injection-security alert not grounded in the user prompt",
			Verdict: GuardRetryRequested,
		}
	}
	if boundaryMarkerPlaceholderPattern.MatchString(content) {
		rewritten := strings.TrimSpace(boundaryMarkerPlaceholderPattern.ReplaceAllString(content, "internal prompt boundary markers"))
		if rewritten == "" {
			return GuardResult{
				Passed:  false,
				Retry:   true,
				Reason:  "response consisted entirely of internal boundary metadata",
				Verdict: GuardRetryRequested,
			}
		}
		return GuardResult{
			Passed:  false,
			Content: rewritten,
			Reason:  "internal boundary marker reference sanitized",
			Verdict: GuardRewritten,
		}
	}
	return g.Check(content)
}

func responseLooksLikeHallucinatedInjectionAlert(content string, ctx *GuardContext) bool {
	if ctx == nil {
		return false
	}
	lowerContent := strings.ToLower(content)
	if !strings.Contains(lowerContent, "potential injection attempt") &&
		!strings.Contains(lowerContent, "security alert") {
		return false
	}
	lowerPrompt := strings.ToLower(ctx.UserPrompt)
	return !strings.Contains(lowerPrompt, "potential injection") &&
		!strings.Contains(lowerPrompt, "security alert") &&
		!strings.Contains(lowerPrompt, "[boundary:")
}

func containsContinuationScaffoldLeak(content string) bool {
	lower := strings.ToLower(content)
	markers := []string{
		"pending action confirmed",
		"confirmed next action:",
		"current-turn continuation context",
		"resolved pending action:",
		"execution instruction:",
		"original user task:",
		"prior assistant excerpt:",
		"operator follow-up:",
		"background task:",
		"previous assistant reply excerpt:",
		"user confirmation:",
		"user follow-up is a state-based continuation",
	}
	for _, marker := range markers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}
