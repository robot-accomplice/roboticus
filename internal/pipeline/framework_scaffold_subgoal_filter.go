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
