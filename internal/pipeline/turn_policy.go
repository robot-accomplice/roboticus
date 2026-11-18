package pipeline

import (
	"strings"
)

type TurnWeight string

const (
	TurnWeightLight    TurnWeight = "light"
	TurnWeightStandard TurnWeight = "standard"
	TurnWeightHeavy    TurnWeight = "heavy"
)

type ToolProfile string

const (
	ToolProfileDefault                  ToolProfile = "default"
	ToolProfileFocusedAuthoring         ToolProfile = "focused_authoring"
	ToolProfileFocusedAnalysisAuthoring ToolProfile = "focused_analysis_authoring"
	ToolProfileFocusedSourceCode        ToolProfile = "focused_source_code"
	ToolProfileFocusedInspection        ToolProfile = "focused_inspection"
	ToolProfileFocusedScheduling        ToolProfile = "focused_scheduling"
	ToolProfileFocusedWebRead           ToolProfile = "focused_web_read"
	ToolProfileFocusedMemoryAction      ToolProfile = "focused_memory_action"
	ToolProfileFocusedToolDemonstration ToolProfile = "focused_tool_demonstration"
	ToolProfileFocusedDelegation        ToolProfile = "focused_delegation"
)

type TurnEnvelopePolicy struct {
	Weight                 TurnWeight
	ContextBudget          int
	AllowRetrieval         bool
	LightweightToolSurface bool
	MaxTools               int
	AllowRetryExpansion    bool
	RequireArtifactWrite   bool
	RequireDelegation      bool
	AllowAuthorityMutation bool
	ToolProfile            ToolProfile
	Reason                 string
	// WidenedSurface marks a policy produced by Expanded() to recover a real
	// registered tool the model reached for off a narrow focused surface. The widen
	// honors the model's non-authority tool need but must NOT lift the focused
	// envelope's deliberate confinement of authority-mutating tools (the model never
	// reached for those), so authority-write tools are excluded from a widened surface.
	WidenedSurface bool
}

func DeriveTurnEnvelopePolicy(content string, synthesis TaskSynthesis, sessionTurns int) TurnEnvelopePolicy {
	return DeriveTurnEnvelopePolicyWithPerception(content, synthesis, BuildPerception(content, synthesis), sessionTurns)
}

func DeriveTurnEnvelopePolicyWithPerception(content string, synthesis TaskSynthesis, perception PerceptionArtifact, sessionTurns int) TurnEnvelopePolicy {
	return DeriveTurnEnvelopePolicyClassified(content, synthesis, perception, sessionTurns, TurnClassification{})
}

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
	requiresScheduling := looksLikeSchedulingTask(lower) ||
		(cl.LeansScheduling() && !isContextSettingOnlyTurn(lower) &&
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

// synthesisRequestsDelegation reports whether the PLANNER (not a keyword heuristic) decided
// this turn should hand work to a subagent — the model's own classification, robust to any
// phrasing. This is the semantic signal that drives the delegation evidence requirement;
// the keyword profile signal only governs which tools stay on the surface.
func synthesisRequestsDelegation(synthesis TaskSynthesis) bool {
	kind := PlannedActionToKind(synthesis.PlannedAction)
	return kind == PlannedActionDelegateToSpecialist || kind == PlannedActionComposeSubagent
}

// DeriveTurnEnvelopePolicyClassified is DeriveTurnEnvelopePolicyWithPerception
// with the turn's embedding classification. A decisive scheduling-vs-web margin
// (a) counts marker-less scheduler turns as scheduling and (b) wins the
// scheduling-vs-web tie that the web-read case otherwise takes by case order —
// unless the turn carries an explicit URL, which is unambiguously web. A zero
// classification degrades to the lexical-only behavior.
func DeriveTurnEnvelopePolicyClassified(content string, synthesis TaskSynthesis, perception PerceptionArtifact, sessionTurns int, cl TurnClassification) TurnEnvelopePolicy {
	sig := deriveTurnPolicySignals(content, perception, cl)
	if policy, ok := focusedTurnPolicy(sig, synthesis, content); ok {
		return policy
	}
	words := sig.words
	requiresInspection := sig.requiresInspection

	switch {
	case synthesis.Complexity == "complex" || synthesis.Intent == "code":
		return TurnEnvelopePolicy{
			Weight:              TurnWeightHeavy,
			ContextBudget:       defaultTokenBudget,
			AllowRetrieval:      true,
			AllowRetryExpansion: false,
			Reason:              "complex or action-oriented turn requires the full adaptive envelope",
		}
	case synthesis.Intent == "task":
		return TurnEnvelopePolicy{
			Weight:              TurnWeightHeavy,
			ContextBudget:       defaultTokenBudget,
			AllowRetrieval:      true,
			AllowRetryExpansion: false,
			Reason:              "multi-step task requires the full adaptive envelope",
		}
	case requiresInspection:
		// A filesystem-inspection turn the synthesis classified as
		// conversational/question — e.g. a short correction that continues an
		// inspection task ("section, not session. Continue the same task ... name
		// one docs/testing file you observed") — must keep its inspection tools.
		// Without this case it falls through to the lightweight branch below, gets
		// an empty tool surface (MaxTools=0), and the loop then rejects the model's
		// read_file call as out-of-surface (2026-06-10 freeze-break soak:
		// correction_semantics, exposed after the canned continuity stage was
		// removed). Task/complex/web/scheduling/authoring turns are already handled
		// by the earlier cases, so this only rescues the otherwise-lightweight
		// inspection turns; focused_inspection pins read_file/list_directory/glob_files.
		return TurnEnvelopePolicy{
			Weight:              TurnWeightStandard,
			ContextBudget:       2048,
			AllowRetrieval:      synthesis.RetrievalNeeded,
			MaxTools:            6,
			AllowRetryExpansion: true,
			ToolProfile:         ToolProfileFocusedInspection,
			Reason:              "filesystem-inspection turn retains inspection tools even when phrased as a short conversational continuation",
		}
	case synthesis.Intent == "question" &&
		looksLikeDerivableDirectFactQuestion(content):
		return TurnEnvelopePolicy{
			Weight:                 TurnWeightLight,
			ContextBudget:          1536,
			AllowRetrieval:         false,
			LightweightToolSurface: true,
			MaxTools:               lightweightRankedMaxTools,
			AllowRetryExpansion:    true,
			Reason:                 "derivable direct-fact questions should stay on a minimal no-retrieval envelope",
		}
	case synthesis.Complexity == "simple" &&
		(synthesis.Intent == "conversational" || synthesis.Intent == "general") &&
		words <= 24:
		return TurnEnvelopePolicy{
			Weight:                 TurnWeightLight,
			ContextBudget:          1536,
			AllowRetrieval:         false,
			LightweightToolSurface: true,
			MaxTools:               lightweightRankedMaxTools,
			AllowRetryExpansion:    true,
			Reason:                 "simple conversational turn should start with a minimal envelope",
		}
	default:
		budget := defaultTokenBudget
		if sessionTurns <= 3 {
			budget = 4096
		}
		return TurnEnvelopePolicy{
			Weight:              TurnWeightStandard,
			ContextBudget:       budget,
			AllowRetrieval:      synthesis.RetrievalNeeded,
			AllowRetryExpansion: true,
			Reason:              "default adaptive envelope for normal turns",
		}
	}
}

func (p TurnEnvelopePolicy) Expanded() TurnEnvelopePolicy {
	// Light per-turn budget surface: widen to the standard full surface.
	if p.Weight == TurnWeightLight {
		return TurnEnvelopePolicy{
			Weight:              TurnWeightStandard,
			ContextBudget:       4096,
			AllowRetrieval:      true,
			AllowRetryExpansion: false,
			Reason:              "light envelope widened after the first pass proved insufficient",
		}
	}
	// Narrow focused envelope (a deliberate per-turn admission list and/or tool cap):
	// when the model deliberately reached for a real registered tool the profile
	// withheld, drop the profile restriction and the cap so the model's expressed tool
	// need is honored on the retry. The model's correct cognition (it knows which tool it
	// needs) overrides the classifier's surface guess — RCA: a focused-delegation envelope
	// shipped ZERO orchestration tools while its reason claimed to retain them, and the
	// grounding judge twice certified the model was truthfully blocked. AllowRetryExpansion
	// is cleared so the surface widens at most once.
	if p.hasFocusedToolProfile() || p.MaxTools > 0 {
		widened := p
		widened.ToolProfile = ToolProfileDefault
		widened.MaxTools = 0
		widened.LightweightToolSurface = false
		widened.AllowRetryExpansion = false
		widened.WidenedSurface = true
		widened.Reason = "focused envelope widened after the model reached for a withheld real tool"
		return widened
	}
	return p
}

// allowsToolSurfaceWiden reports whether this is a NARROW per-turn tool surface — a
// light budget, a focused admission profile, or a tool cap — that can be widened when
// the model deliberately reaches for a real registered tool the surface withheld. A
// full default surface already exposes every tool, so there is nothing to widen.
func (p TurnEnvelopePolicy) allowsToolSurfaceWiden() bool {
	return p.Weight == TurnWeightLight || p.hasFocusedToolProfile() || p.MaxTools > 0
}

// hasFocusedToolProfile reports whether a focused admission profile is set. The zero
// value ("") and ToolProfileDefault both mean "no focused restriction" (full surface).
func (p TurnEnvelopePolicy) hasFocusedToolProfile() bool {
	return p.ToolProfile != "" && p.ToolProfile != ToolProfileDefault
}

func shouldKeepSocialTurnAmbientContextMinimal(policy TurnEnvelopePolicy, synthesis TaskSynthesis) bool {
	return policy.Weight == TurnWeightLight && synthesis.Intent == "conversational"
}

// AlwaysIncluder is the optional interface a ToolPruner may implement to
// declare which tool names are operator-pinned for a given session. The
// pin set survives both `filterToolDefsForPolicy` (operation-class admit
// list) and `MaxTools` truncation: a pinned name that the upstream pruner
// returned must always reach the turn surface, regardless of policy
// admission or truncation order.
//
// Authority-mutation pins are still subject to `policy.AllowAuthorityMutation`
// — pinning a name that mutates the authority layer when the turn does not
// allow it is treated as an operator misconfiguration and the pin is
// honored in the loop's `OperationAuthorityWrite` filter rather than at
// admission time.
type AlwaysIncluder interface {
	AlwaysIncluded(session *Session) []string
}

// focusedTurnPolicy resolves the focused/specific tool-envelope routes
// (context-setting, delegation, web, scheduling, authoring, inspection, and
// direct-execution cases). matched=false means none applied and the caller
// falls through to the adaptive weight tiers. Extracted verbatim from
// DeriveTurnEnvelopePolicyClassified (~120-line function cap).
func focusedTurnPolicy(sig turnPolicySignals, synthesis TaskSynthesis, content string) (TurnEnvelopePolicy, bool) {
	lower := sig.lower
	allowAuthorityMutation := sig.allowAuthorityMutation
	requiresWebRead := sig.requiresWebRead
	requiresWebSourceAuthoring := sig.requiresWebSourceAuthoring
	requiresToolDemonstration := sig.requiresToolDemonstration
	requiresMemoryBackedAction := sig.requiresMemoryBackedAction
	requiresSubagentDelegation := sig.requiresSubagentDelegation
	synthesisDelegation := synthesisRequestsDelegation(synthesis)
	switch {
	case isContextSettingOnlyTurn(lower):
		return policyTrue(TurnEnvelopePolicy{
			Weight:                 TurnWeightLight,
			ContextBudget:          1536,
			AllowRetrieval:         false,
			LightweightToolSurface: true,
			MaxTools:               0,
			AllowRetryExpansion:    true,
			Reason:                 "context-setting alias definition should not expose mutating action tools",
		})
	case requiresSubagentDelegation:
		// Must precede the web-read/authoring branches: a delegation request that
		// merely mentions a "research report" would otherwise route to a web-read
		// envelope whose per-turn filter strips every orchestration tool, leaving
		// the model unable to delegate and thrashing to reload dropped tools. The
		// keyword signal keeps tools on the surface for subagent-related turns; the
		// planner's semantic decision is what actually REQUIRES delegation evidence.
		return policyTrue(TurnEnvelopePolicy{
			Weight:              TurnWeightStandard,
			ContextBudget:       2048,
			AllowRetrieval:      synthesis.RetrievalNeeded,
			MaxTools:            8,
			AllowRetryExpansion: true,
			// RequireDelegation keys on the planner's semantic decision, not a phrase
			// match: a capability/introspection query about subagents shares this profile
			// (tools stay available) but the planner marks it execute_directly, so it is
			// not forced to delegate. A genuine delegation plan, in any phrasing, is.
			RequireDelegation: synthesisDelegation,
			ToolProfile:       ToolProfileFocusedDelegation,
			Reason:            "explicit sub-agent delegation should retain orchestration tools",
		})
	case requiresWebSourceAuthoring:
		return policyTrue(TurnEnvelopePolicy{
			Weight:                 TurnWeightStandard,
			ContextBudget:          2048,
			AllowRetrieval:         synthesis.RetrievalNeeded,
			MaxTools:               8,
			AllowRetryExpansion:    true,
			RequireArtifactWrite:   true,
			AllowAuthorityMutation: allowAuthorityMutation,
			ToolProfile:            ToolProfileFocusedAnalysisAuthoring,
			Reason:                 "web-sourced artifact authoring should retain both source-read and artifact-write tools",
		})
	case requiresWebRead:
		return policyTrue(TurnEnvelopePolicy{
			Weight:              TurnWeightStandard,
			ContextBudget:       2048,
			AllowRetrieval:      false,
			MaxTools:            6,
			AllowRetryExpansion: true,
			ToolProfile:         ToolProfileFocusedWebRead,
			Reason:              "public web/browser request should use a focused web-read tool envelope",
		})
	case requiresToolDemonstration:
		return policyTrue(TurnEnvelopePolicy{
			Weight:              TurnWeightStandard,
			ContextBudget:       2048,
			AllowRetrieval:      false,
			MaxTools:            8,
			AllowRetryExpansion: true,
			ToolProfile:         ToolProfileFocusedToolDemonstration,
			Reason:              "generic tool demonstration should use a bounded non-inventory tool surface",
		})
	case requiresMemoryBackedAction:
		return policyTrue(TurnEnvelopePolicy{
			Weight:              TurnWeightStandard,
			ContextBudget:       2048,
			AllowRetrieval:      true,
			MaxTools:            8,
			AllowRetryExpansion: true,
			ToolProfile:         ToolProfileFocusedMemoryAction,
			Reason:              "memory-backed proactive action should use focused memory and runtime evidence",
		})
	}
	if policy, ok := focusedExecutionTurnPolicy(sig, synthesis, content); ok {
		return policy, true
	}
	return TurnEnvelopePolicy{}, false
}

func policyTrue(p TurnEnvelopePolicy) (TurnEnvelopePolicy, bool) { return p, true }

// focusedExecutionTurnPolicy resolves the source-code, scheduling, and
// authoring-execution focused routes. matched=false falls through to the
// adaptive tiers. Extracted verbatim from focusedTurnPolicy (~120-line cap).
func focusedExecutionTurnPolicy(sig turnPolicySignals, synthesis TaskSynthesis, content string) (TurnEnvelopePolicy, bool) {
	requiresArtifactWrite := sig.requiresArtifactWrite
	allowAuthorityMutation := sig.allowAuthorityMutation
	requiresInspection := sig.requiresInspection
	requiresAnalysisAuthoring := sig.requiresAnalysisAuthoring
	requiresScheduling := sig.requiresScheduling
	switch {
	case synthesis.Intent == "code" &&
		synthesis.PlannedAction == "execute_directly" &&
		looksLikeSourceBackedCodeTask(content):
		return policyTrue(TurnEnvelopePolicy{
			Weight:              TurnWeightStandard,
			ContextBudget:       3072,
			AllowRetrieval:      synthesis.RetrievalNeeded,
			MaxTools:            8,
			AllowRetryExpansion: true,
			ToolProfile:         ToolProfileFocusedSourceCode,
			Reason:              "source-backed code surgery should stay on a repo-grounded focused execution envelope",
		})
	case synthesis.PlannedAction == "execute_directly" && requiresScheduling:
		return policyTrue(TurnEnvelopePolicy{
			Weight:                 TurnWeightStandard,
			ContextBudget:          2048,
			AllowRetrieval:         false,
			MaxTools:               4,
			AllowRetryExpansion:    true,
			AllowAuthorityMutation: false,
			ToolProfile:            ToolProfileFocusedScheduling,
			Reason:                 "direct scheduling should stay on a focused scheduling envelope",
		})
	case requiresAnalysisAuthoring:
		// Inspection-backed authoring (read sources, then write an artifact) must
		// retain BOTH read and write tools regardless of how synthesis labeled the
		// intent. Previously only the synthesis.Intent=="task" branch below set this;
		// a turn classified general/conversational lost the contract.
		return policyTrue(TurnEnvelopePolicy{
			Weight:                 TurnWeightStandard,
			ContextBudget:          2048,
			AllowRetrieval:         synthesis.RetrievalNeeded,
			MaxTools:               8,
			AllowRetryExpansion:    true,
			RequireArtifactWrite:   true,
			AllowAuthorityMutation: allowAuthorityMutation,
			ToolProfile:            ToolProfileFocusedAnalysisAuthoring,
			Reason:                 "inspection-backed artifact authoring retains source-read and artifact-write tools regardless of classified intent",
		})
	case requiresArtifactWrite:
		// A turn that names an artifact destination and asks to write it must carry
		// RequireArtifactWrite — which becomes RequiredActionEvidence and drives the
		// write-tool pin — EVEN when synthesis labels it general/conversational
		// rather than task. Live exposure (2026-06-10 freeze-break soak): "Create a
		// note at tmp/x.md ... write the file" classified as general, so
		// RequireArtifactWrite was never set, the write tool was pruned off the
		// selected surface, and the loop rejected the model's write_file call. The
		// earlier web-source/web-read/scheduling/demo/memory cases still take
		// precedence; this only rescues plain artifact-write turns the task branch
		// missed because of their classified intent.
		return policyTrue(TurnEnvelopePolicy{
			Weight:                 TurnWeightStandard,
			ContextBudget:          2048,
			AllowRetrieval:         synthesis.RetrievalNeeded,
			MaxTools:               6,
			AllowRetryExpansion:    true,
			RequireArtifactWrite:   true,
			AllowAuthorityMutation: allowAuthorityMutation,
			ToolProfile:            toolProfileForTurn(true, allowAuthorityMutation),
			Reason:                 "artifact-write turn retains its write tool even when classified as a non-task turn",
		})
	case synthesis.Intent == "task" &&
		synthesis.PlannedAction == "execute_directly" &&
		(synthesis.Complexity == "simple" || requiresArtifactWrite || requiresInspection || requiresAnalysisAuthoring):
		profile := toolProfileForTurn(requiresArtifactWrite, allowAuthorityMutation)
		maxTools := 6
		if requiresAnalysisAuthoring {
			profile = ToolProfileFocusedAnalysisAuthoring
			maxTools = 8
		} else if !requiresArtifactWrite && requiresInspection {
			profile = ToolProfileFocusedInspection
		}
		return policyTrue(TurnEnvelopePolicy{
			Weight:                 TurnWeightStandard,
			ContextBudget:          2048,
			AllowRetrieval:         synthesis.RetrievalNeeded,
			MaxTools:               maxTools,
			AllowRetryExpansion:    true,
			RequireArtifactWrite:   requiresArtifactWrite,
			AllowAuthorityMutation: allowAuthorityMutation,
			ToolProfile:            profile,
			Reason:                 directExecutionPolicyReason(requiresArtifactWrite, requiresInspection, requiresAnalysisAuthoring),
		})
	}
	return TurnEnvelopePolicy{}, false
}
