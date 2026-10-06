package pipeline

import "strings"

// frameworkContinuationScaffoldMarkers are the framework-injected continuation
// scaffold phrases that must never reach a user-visible or durably-mined
// transcript (enforced by assertNoFrameworkContinuationScaffold). On a
// continuation turn the verifier's subgoals are decomposed from prompt text that
// already carries this scaffold, so a scaffold header line can appear as a
// "subgoal." Naming such a subgoal in the subgoal_coverage retry feedback would
// re-introduce the scaffold into mined memory — the exact leak the guard bans.
var frameworkContinuationScaffoldMarkers = []string{
	"current-turn continuation context",
	"user follow-up is a pending-action continuation",
	"previous assistant reply excerpt",
}

// subgoalIsFrameworkScaffold reports whether a subgoal line is framework
// continuation scaffolding rather than a genuine user-requested part. Such lines
// are excluded from the user-facing subgoal_coverage detail (they are still
// counted toward coverage; only their text is withheld from the named feedback).
func subgoalIsFrameworkScaffold(subgoal string) bool {
	lower := strings.ToLower(subgoal)
	for _, marker := range frameworkContinuationScaffoldMarkers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// subgoalIsNonContentDirective reports whether a decomposed subgoal is a
// directive about HOW to answer — brevity/format, which tool to use, method
// ("use tools rather than answering from memory"), or a conditional fallback
// ("if the source is unavailable, say the blocker") — rather than a CONTENT part
// the answer must carry. The keyword coverage matcher (verificationGoalCovered)
// can never credit these: a correct answer satisfies them by its form/method,
// not by restating their keywords, so they produce false subgoal_coverage
// failures. Each is already enforced by a dedicated gate (output-contract for
// brevity, tool-evidence for routing/method, freshness for conditional external
// evidence), so counting them as content coverage is double-jeopardy. Conservative
// by design — matches only unambiguous directives so genuine content (even with a
// brevity modifier, e.g. "return briefly to the topic") is never excluded.
// (soak RCA: subgoal_coverage false-negatives, issue KOP-11 (#172).)
func subgoalIsNonContentDirective(subgoal string) bool {
	g := strings.TrimSpace(strings.ToLower(subgoal))
	if g == "" {
		return false
	}
	// Brevity / length constraint standing alone as a "part".
	if strings.HasPrefix(g, "keep it ") && containsAny(g, "brief", "short", "concise", "simple") {
		return true
	}
	if g == "be brief" || g == "be concise" || g == "briefly" {
		return true
	}
	// Method: answer from tools/evidence rather than memory.
	if containsAny(g, "rather than answering from memory", "not from memory",
		"do not answer from memory", "don't answer from memory") {
		return true
	}
	// Tool-routing: "use <a/the/any> ... tool/mcp/browser/web/external evidence ...".
	if strings.HasPrefix(g, "use ") &&
		containsAny(g, " tool", "mcp", "browser", "web tool", "playwright", "external evidence") {
		return true
	}
	// Conditional fallback about source availability ("if ... unavailable ... say ...").
	if strings.Contains(g, "if") && strings.Contains(g, "say") &&
		containsAny(g, "unavailable", "cannot verify", "can't verify", "cannot reach", "can't reach") {
		return true
	}
	return false
}

// contentCoverageSubgoals returns the subgoals that represent CONTENT the answer
// must carry, excluding non-content directives (see subgoalIsNonContentDirective)
// that the keyword coverage matcher cannot credit and that dedicated gates already
// enforce. Used to size the subgoal_coverage denominator so form/method directives
// never fire a false coverage failure on a complete answer (issue KOP-11 (#172)).
func contentCoverageSubgoals(subgoals []string) []string {
	out := make([]string, 0, len(subgoals))
	for _, goal := range subgoals {
		if subgoalIsNonContentDirective(goal) {
			continue
		}
		out = append(out, goal)
	}
	return out
}

// nameableUncoveredSubgoals returns the uncovered subgoals safe to surface in
// retry feedback, dropping framework continuation scaffolds so they never leak
// into the durable transcript.
func nameableUncoveredSubgoals(uncovered []string) []string {
	nameable := make([]string, 0, len(uncovered))
	for _, goal := range uncovered {
		if subgoalIsFrameworkScaffold(goal) {
			continue
		}
		nameable = append(nameable, goal)
	}
	return nameable
}
