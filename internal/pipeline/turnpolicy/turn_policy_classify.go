// Code organization: part of package pipeline, split from turn_policy.go (~500-line cap).
package turnpolicy

import (
	"roboticus/internal/pipeline/classify"
	"roboticus/internal/pipeline/turntext"
	"strings"
)

// requiresSubagentDelegationTurn reports whether the turn belongs on the
// focused-delegation tool surface. Two layers, floor plus extension.
//
// looksLikeSubagentDelegationTask is the FLOOR and decides YES on its own. The head
// only EXTENDS coverage to the paraphrases the floor misses ("helpers", "workers",
// "fan this out"). The head never vetoes the floor, so an unclassified turn (no
// embedder, or an embed failure) keeps today's behaviour exactly.
//
// The extension is PRECISION-biased, which is the opposite of the usual rescue head.
// ToolProfileFocusedDelegation is EXCLUSIVE, not a pure widener: its arm of
// ToolAllowedForPolicy in turn_policy_priority.go admits only delegation,
// capability-inventory, task-inspection, runtime-context-read and (with
// AllowRetrieval) memory-read tools. Web read, filesystem and authoring are stripped.
// The delegation branch also sits EARLY in the focusedTurnPolicy switch, ahead of the
// web-read and authoring branches. So a false positive costs a heavy research turn its
// tools, while a miss on the explicit class cannot happen, because the floor owns it.
//
// The class is MOOD-BLIND. An order to delegate and a question about the roster need
// the same tools present. The OBLIGATION to delegate is set by the planner through
// RequireDelegation, never by this predicate.
func requiresSubagentDelegationTurn(lower string, cl classify.TurnClassification) bool {
	return turntext.LooksLikeSubagentDelegationTask(lower) || cl.LeansDelegationTask()
}

// containsExplicitURL reports whether the turn carries a literal URL — the
// unambiguous web-read signal that the scheduling-vs-web tie-break must never
// override (mirrors the URL fast path in HasExplicitWebURL).
func containsExplicitURL(lower string) bool {
	return strings.Contains(lower, "http://") ||
		strings.Contains(lower, "https://") ||
		strings.Contains(lower, "www.")
}

// isContextSettingOnlyTurn reports whether the turn only DEFINES a term or a reply
// convention for later turns, and asks for no work now.
//
// KOP-428 ruling, 2026-11-29: this predicate KEEPS its lexical floor and gets NO
// semantic head. Recorded here rather than deferred, because the P2a rule asks every
// keyword predicate for a ruling.
//
// Three reasons, in order of weight:
//
//  1. It NARROWS harder than any other predicate in the pipeline. Its branch sets
//     MaxTools 0 and AllowRetrieval false, and it is the FIRST case in the
//     focusedTurnPolicy switch. A false positive takes every tool off the turn, and
//     no branch downstream can give them back. A head widens recall by construction,
//     so a head here widens the most destructive branch in the switch.
//  2. It is already high precision. It needs TWO conjunct markers, a context-definition
//     marker AND a reply-only marker. It fired 0 times in 154 live turns.
//  3. It has FOUR call sites with four different meanings: the policy branch
//     (turn_policy.go), the scheduling veto (turn_policy_signals.go), the inspection
//     veto (inspection_turn.go) and a conjunct inside isFutureScopedOutputContract
//     (text_predicates.go). One head would change four behaviours at once, and the
//     soak corpora that would justify it differ per site.
//
// Revisit only with live evidence of a MISS that costs something: a turn that defines
// a convention, asks for no work, and still spends a tool budget.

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

// communicationQuestionPrefixes mark a turn that ASKS about sending rather than
// ordering a send. A capability question ("can you send email?") must not take a send
// obligation: no answer to it can be discharged by a send, so the obligation would
// deadlock the turn the way the 2026-08-12 scheduling obligation did.
//
// KOP-428 P2b removed the POSITIVE keyword list and gave the positive case to a
// trained head. This veto stays, and runs BEFORE the head. The narrowing/widening
// rule that governed the P2a deletions does not transfer here: it weighs tool
// SURFACE, where a lost predicate only confines the agent. This predicate sets an
// OBLIGATION, where a false positive stalls the turn outright. So the lexical vetoes
// are kept as a hard floor under the head rather than folded into it, and the head
// decides only whether to fire, never whether to suppress.
var communicationQuestionPrefixes = []string{
	"can you", "could you", "are you able", "do you have", "is it possible",
	"how do i", "how do you", "how can", "what ", "which ", "why ",
	"did you", "have you", "are there", "is there",
}

// communicationNegations suppress the signal. Fail toward NO obligation: a missed
// obligation leaves today's behavior, a false one stalls a turn that cannot discharge it.
var communicationNegations = []string{"do not send", "don't send", "never send", "do not email", "don't email"}

// communicationNarrativeMarkers identify past-tense reported speech or background
// context (recorded 2026-12-27, turn a8b61c7b: "This is also relevant because they
// told me that they were going to fund..."). These sit closer to the communication
// command centroid ("tell the team...") than to the question centroid, so without a
// veto they attach a false hard send obligation (#457). Suppressed only when the
// turn does not also carry an explicit send imperative.
var communicationNarrativeMarkers = []string{
	"they told me", "he told me", "she told me", "told me that", "told us that",
	"this is also relevant because", "here's the information about", "here is the information about",
}

// explicitSendImperativeMarkers preserve a genuine send order that happens to include
// reported background context (e.g. "they told me the date moved, email Zack now").
var explicitSendImperativeMarkers = []string{
	"send ", "email ", "reply ", "forward ", "post ", "ping ", "tell ", "let ", "write back",
}

func isReportedNarrativeWithoutSendImperative(lower string) bool {
	matchedNarrative := false
	for _, marker := range communicationNarrativeMarkers {
		if strings.Contains(lower, marker) {
			matchedNarrative = true
			break
		}
	}
	if !matchedNarrative {
		return false
	}
	for _, cmd := range explicitSendImperativeMarkers {
		if strings.Contains(lower, cmd) {
			return false
		}
	}
	return true
}

// requiresCommunicationSend reports an instruction to send a message to an outside
// recipient. Keyed on the COMMAND, not on the topic: a turn that merely mentions mail,
// asks whether sending is possible, or recounts reported speech is not a send turn.
//
// Two layers, in this order. The lexical vetoes above decide NO on their own. Only
// then does the communication head decide YES. An unclassified turn (no embedder, or
// an embed failure) therefore takes no obligation, which matches every sibling head.
func requiresCommunicationSend(lower string, cl classify.TurnClassification) bool {
	trimmed := strings.TrimSpace(lower)
	if trimmed == "" {
		return false
	}
	for _, negation := range communicationNegations {
		if strings.Contains(trimmed, negation) {
			return false
		}
	}
	for _, prefix := range communicationQuestionPrefixes {
		if strings.HasPrefix(trimmed, prefix) {
			return false
		}
	}
	if isReportedNarrativeWithoutSendImperative(trimmed) {
		return false
	}
	return cl.LeansCommunicationCommand()
}
