// Code organization: part of package pipeline, split from turn_policy.go (~500-line cap).
// Holds the routing-predicate derivation for a turn; turn_policy.go holds the decision
// table that consumes it.
package turnpolicy

import (
	"kopos/internal/pipeline/artifacts"
	"kopos/internal/pipeline/classify"
	"kopos/internal/pipeline/perception"
	"kopos/internal/pipeline/turntext"
	"strings"
)

// turnPolicySignals bundles the derived routing predicates consumed by the
// DeriveTurnEnvelopePolicyClassified decision table. Extracted so the predicate
// derivation and the policy switch each stay under the ~120-line function cap.
type turnPolicySignals struct {
	words                      int
	lower                      string
	requiresArtifactWrite      bool
	forbidArtifactWrite        bool
	requiresInspection         bool
	requiresAnalysisAuthoring  bool
	requiresScheduling         bool
	requiresWebRead            bool
	requiresWebSourceAuthoring bool
	requiresMemoryBackedAction bool
	requiresSubagentDelegation bool
}

// deriveTurnPolicySignals computes the routing predicates for a turn. Extracted
// verbatim from DeriveTurnEnvelopePolicyClassified's preamble (~120-line cap).
func deriveTurnPolicySignals(content string, percept perception.PerceptionArtifact, cl classify.TurnClassification) turnPolicySignals {
	lower := strings.ToLower(content)
	hasRefusal := turntext.HasAnyRefusal(lower)
	forbidArtifactWrite := hasRefusal && !turntext.HasPositiveWriteClause(lower)
	requiresArtifactWrite := !hasRefusal && !turntext.IsExplanatoryHowToQuestion(lower) &&
		(len(artifacts.ParseExpectedArtifactSpecs(content)) > 0 ||
			artifacts.LooksLikeArtifactWriteRetryTurn(content) ||
			turntext.LooksLikeBoundedAuthoringTask(lower) ||
			turntext.LooksLikeFilesystemAuthoringTurn(lower))
	requiresInspection := turntext.LooksLikeFocusedInspectionTurn(content, cl.LeansInspection())
	requiresAnalysisAuthoring := turntext.LooksLikeInspectionBackedArtifactAuthoring(content, cl)
	// KOP-428: the scheduling head (LeansScheduling) alone decides; the scheduling
	// keyword list is gone. The lean yields to:
	//   - an explicit filesystem obligation (artifact-write, inspection, or
	//     inspection-backed authoring). Live freeze-break soak: "Create a Markdown
	//     note at tmp/x.md ... write the file" and the inspection continuation
	//     "section, not session ... name one docs/testing file you observed" both
	//     leaned scheduling, so write_file / list_directory were pruned off the surface.
	//   - return-to-prior-topic and recall-of-prior-observation continuations, which
	//     resume a conversation rather than start a scheduling task (live run-6:
	//     "Return to the original topic..." armed task_deferral with scheduling
	//     obligations a discussion answer cannot satisfy).
	//   - a social lean (KOP-217): "Greet me briefly." crossed the scheduling margin;
	//     the social head scores it +0.0825 against a 0.0 cut, while every held-out
	//     scheduler turn scores <= -0.0565 (TestTurnSocialCalibrationSoak).
	requiresScheduling := cl.LeansScheduling() && !cl.LeansSocial() && !turntext.IsContextSettingOnlyTurn(lower) &&
		!requiresArtifactWrite && !requiresInspection && !requiresAnalysisAuthoring &&
		!turntext.ReturnToPriorTopicPrompt(lower) && !turntext.RecallsPriorObservationTurn(lower)
	requiresWebRead := percept.SourceOfTruth == perception.SourceExternal &&
		(containsExplicitURL(lower) || (cl.LeansLiveWeb() && !turntext.LooksLikeLocalSystemStatusTurn(lower)))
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
		forbidArtifactWrite:        forbidArtifactWrite,
		requiresInspection:         requiresInspection,
		requiresAnalysisAuthoring:  requiresAnalysisAuthoring,
		requiresScheduling:         requiresScheduling,
		requiresWebRead:            requiresWebRead,
		requiresWebSourceAuthoring: requiresArtifactWrite && requiresWebRead,
		requiresMemoryBackedAction: turntext.LooksLikeMemoryBackedActionTask(lower) || cl.LeansMemoryBackedAction(),
		requiresSubagentDelegation: requiresSubagentDelegationTurn(lower, cl),
	}
}
