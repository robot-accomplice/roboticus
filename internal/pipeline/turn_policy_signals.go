// Code organization: part of package pipeline, split from turn_policy.go (~500-line cap).
// Holds the routing-predicate derivation for a turn; turn_policy.go holds the decision
// table that consumes it.
package pipeline

import "strings"

// turnPolicySignals bundles the derived routing predicates consumed by the
// DeriveTurnEnvelopePolicyClassified decision table. Extracted so the predicate
// derivation and the policy switch each stay under the ~120-line function cap.
type turnPolicySignals struct {
	words                      int
	lower                      string
	requiresArtifactWrite      bool
	allowAuthorityMutation     bool
	requiresInspection         bool
	requiresAnalysisAuthoring  bool
	requiresScheduling         bool
	requiresWebRead            bool
	requiresWebSourceAuthoring bool
	requiresToolDemonstration  bool
	requiresMemoryBackedAction bool
	requiresSubagentDelegation bool
}

// deriveTurnPolicySignals computes the routing predicates for a turn. Extracted
// verbatim from DeriveTurnEnvelopePolicyClassified's preamble (~120-line cap).
func deriveTurnPolicySignals(content string, perception PerceptionArtifact, cl TurnClassification) turnPolicySignals {
	lower := strings.ToLower(content)
	requiresArtifactWrite := len(ParseExpectedArtifactSpecs(content)) > 0 ||
		looksLikeArtifactWriteRetryTurn(content) ||
		looksLikeBoundedAuthoringTask(lower) ||
		looksLikeFilesystemAuthoringTurn(lower)
	requiresInspection := looksLikeFocusedInspectionTurn(content, cl.LeansInspection())
	requiresAnalysisAuthoring := looksLikeInspectionBackedArtifactAuthoring(content, cl)
	// The FUZZY embedding scheduling-lean must not steal a turn that carries an
	// explicit filesystem obligation (artifact-write, inspection, or
	// inspection-backed authoring). Live freeze-break soak exposed two misroutes
	// the lean caused: "Create a Markdown note at tmp/x.md ... write the file" and
	// the inspection continuation "section, not session ... name one docs/testing
	// file you observed" both scored as scheduling-leaning, so the scheduling case
	// preempted the correct case — RequireArtifactWrite / the inspection profile
	// were never set, and write_file / list_directory were pruned off the surface
	// and rejected. An EXPLICIT scheduling keyword (looksLikeSchedulingTask) still
	// wins (a genuine "set up a cron that writes report.md" is unaffected); only the
	// margin-only lean yields to a stronger explicit filesystem obligation.
	// The margin-only lean also yields to return-to-prior-topic and
	// recall-of-prior-observation continuations: those resume existing
	// conversation rather than initiate a scheduling task. Live run-6 fact: the
	// lean routed "Return to the original topic..." onto the scheduling envelope
	// (looksLikeSchedulingTask=false), arming task_deferral with
	// scheduling-evidence obligations a discussion answer cannot satisfy.
	// KOP-217: the margin-only lean also yields to a social lean. "Greet me
	// briefly." crossed the scheduling margin; the social head scores it +0.0825
	// against a 0.0 cut, while every held-out scheduler turn scores <= -0.0565
	// (TestTurnSocialCalibrationSoak), so the yield cannot strip a real scheduler.
	requiresScheduling := looksLikeSchedulingTask(lower) ||
		(cl.LeansScheduling() && !cl.LeansSocial() && !isContextSettingOnlyTurn(lower) &&
			!requiresArtifactWrite && !requiresInspection && !requiresAnalysisAuthoring &&
			!returnToPriorTopicPrompt(lower) && !recallsPriorObservationTurn(lower))
	requiresWebRead := perception.SourceOfTruth == SourceExternal && IsFreshExternalInfoRequest(content)
	// Scheduling-vs-web tie-break: web-read wins by case order below, which was
	// the live-verified misroute for scheduler questions that also smell like
	// live info. A decisive scheduling margin flips the tie — except for turns
	// with an explicit URL, where web intent is not in question.
	if requiresWebRead && requiresScheduling && cl.LeansScheduling() && !containsExplicitURL(lower) {
		requiresWebRead = false
	}
	return turnPolicySignals{
		words:                      len(strings.Fields(strings.TrimSpace(content))),
		lower:                      lower,
		requiresArtifactWrite:      requiresArtifactWrite,
		allowAuthorityMutation:     requiresExplicitAuthorityMutation(content),
		requiresInspection:         requiresInspection,
		requiresAnalysisAuthoring:  requiresAnalysisAuthoring,
		requiresScheduling:         requiresScheduling,
		requiresWebRead:            requiresWebRead,
		requiresWebSourceAuthoring: requiresArtifactWrite && requiresWebRead,
		requiresToolDemonstration:  looksLikeToolDemonstrationTurn(lower),
		requiresMemoryBackedAction: looksLikeMemoryBackedActionTask(lower),
		requiresSubagentDelegation: looksLikeSubagentDelegationTask(lower),
	}
}
