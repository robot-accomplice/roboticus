package turnpolicy

import (
	"kopos/internal/core"
	"kopos/internal/pipeline/classify"
	"kopos/internal/pipeline/perception"
	"kopos/internal/pipeline/tasksynth"
	"kopos/internal/pipeline/turntext"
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
	// ForbidArtifactWrite is set when the user prompt contains a refusal
	// ("do not", "don't", "must not", "never", "no circumstances") with no
	// positive write instruction, so focused_inspection withholds write tools (#348).
	ForbidArtifactWrite bool
	RequireDelegation   bool
	ToolProfile            ToolProfile
	// RequireCommunication marks a turn whose user text is an explicit instruction to
	// SEND a message out (mail, chat, reply). It obliges the turn to produce data_write
	// evidence, so a turn that only ANNOUNCES a send cannot finalize. See
	// requiredActionEvidenceForTurnPolicy for the recorded defect.
	RequireCommunication bool
	// SuggestCommunication marks a turn where the communication head fired but the turn
	// also leans social (a greeting, thanks, banter). The head cannot tell those apart:
	// measured 2026-12-05 on the bundled nomic embedder, "good morning, Duncan!" scored
	// +0.0181 and "Good morning Duncan" +0.0216 against the +0.016 cut, while the
	// greeting-shaped order "wish the team a good morning in slack" scored +0.0196. So no
	// cut separates them, and a hard obligation on a greeting told the agent to answer
	// "good morning" with a missing-send-tool blocker. Such a turn gets NO obligation, only
	// a conditional note: the model decides from the user's words whether a send was
	// asked for. Exactly one of RequireCommunication and SuggestCommunication can be set.
	SuggestCommunication bool
	Reason               string
	// WidenedSurface marks a policy produced by Expanded() to recover a real
	// registered tool the model reached for off a narrow focused surface. The widen
	// honors the model's non-authority tool need but must NOT lift the focused
	// envelope's deliberate confinement of authority-mutating tools (the model never
	// reached for those), so authority-write tools are excluded from a widened surface.
	WidenedSurface bool

	// sizes are the envelope sizes the policy was derived with; Expanded sizes the widened envelope
	// from them. Nil (a policy built by hand) means the defaults.
	sizes *core.TurnEnvelopesConfig
}

// envelopes returns the sizes the policy was derived with, or the defaults.
func (p TurnEnvelopePolicy) envelopes() core.TurnEnvelopesConfig {
	if p.sizes != nil {
		return *p.sizes
	}
	return core.DefaultTurnEnvelopes
}

func DeriveTurnEnvelopePolicy(content string, synthesis tasksynth.TaskSynthesis, sessionTurns int) TurnEnvelopePolicy {
	return DeriveTurnEnvelopePolicyWithPerception(content, synthesis, perception.BuildPerception(content, synthesis), sessionTurns)
}

func DeriveTurnEnvelopePolicyWithPerception(content string, synthesis tasksynth.TaskSynthesis, percept perception.PerceptionArtifact, sessionTurns int) TurnEnvelopePolicy {
	return DeriveTurnEnvelopePolicyClassified(content, synthesis, percept, sessionTurns, classify.TurnClassification{}, core.TurnEnvelopesConfig{})
}

// synthesisRequestsDelegation reports whether the PLANNER (not a keyword heuristic) decided
// this turn should hand work to a subagent — the model's own classification, robust to any
// phrasing. This is the semantic signal that drives the delegation evidence requirement;
// the keyword profile signal only governs which tools stay on the surface.
func synthesisRequestsDelegation(synthesis tasksynth.TaskSynthesis) bool {
	kind := tasksynth.PlannedActionToKind(synthesis.PlannedAction)
	return kind == tasksynth.PlannedActionDelegateToSpecialist || kind == tasksynth.PlannedActionComposeSubagent
}

// DeriveTurnEnvelopePolicyClassified is DeriveTurnEnvelopePolicyWithPerception
// with the turn's embedding classification. A decisive scheduling-vs-web margin
// (a) counts marker-less scheduler turns as scheduling and (b) wins the
// scheduling-vs-web tie that the web-read case otherwise takes by case order —
// unless the turn carries an explicit URL, which is unambiguously web. A zero
// classification degrades to the lexical-only behavior.
// It takes the operator's envelope sizes ([turn_envelopes]). Unset sizes are the defaults. The
// decision table picks the kind of envelope; the sizes decide how large it is.
func DeriveTurnEnvelopePolicyClassified(content string, synthesis tasksynth.TaskSynthesis, percept perception.PerceptionArtifact, sessionTurns int, cl classify.TurnClassification, sizes core.TurnEnvelopesConfig) TurnEnvelopePolicy {
	s := sizes.Resolved()
	policy := deriveTurnEnvelopePolicyClassified(content, synthesis, percept, sessionTurns, cl, s)
	policy.sizes = &s
	// Set at the single exit, not in the branches: the decision table below has seven
	// return points plus focusedTurnPolicy, and a send imperative can land in any of
	// them (the recorded sends classified as intent "task", which carries no profile
	// at all). Setting the flag per branch would leave the rest of the table silently
	// uncovered, which is exactly how the obligation came to be missing.
	if requiresCommunicationSend(strings.ToLower(content), cl) {
		// A social lean demotes the obligation to a conditional note: see SuggestCommunication.
		policy.RequireCommunication = !cl.LeansSocial()
		policy.SuggestCommunication = cl.LeansSocial()
	}
	return policy
}

func deriveTurnEnvelopePolicyClassified(content string, synthesis tasksynth.TaskSynthesis, percept perception.PerceptionArtifact, sessionTurns int, cl classify.TurnClassification, s core.TurnEnvelopesConfig) TurnEnvelopePolicy {
	sig := deriveTurnPolicySignals(content, percept, cl)
	if policy, ok := focusedTurnPolicy(sig, synthesis, content, s); ok {
		return policy
	}
	words := sig.words
	requiresInspection := sig.requiresInspection

	switch {
	case synthesis.Complexity == "complex":
		return TurnEnvelopePolicy{
			Weight:        TurnWeightHeavy,
			ContextBudget: s.Heavy.ContextBudget, MaxTools: s.Heavy.MaxTools,
			AllowRetrieval:      true,
			AllowRetryExpansion: false,
			Reason:              "complex or action-oriented turn requires the full adaptive envelope",
		}
	case synthesis.Intent == "task":
		return TurnEnvelopePolicy{
			Weight:        TurnWeightHeavy,
			ContextBudget: s.Heavy.ContextBudget, MaxTools: s.Heavy.MaxTools,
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
			Weight:        TurnWeightStandard,
			ContextBudget: s.Inspection.ContextBudget, MaxTools: s.Inspection.MaxTools,
			AllowRetrieval:      synthesis.RetrievalNeeded,
			AllowRetryExpansion: true,
			ForbidArtifactWrite: sig.forbidArtifactWrite,
			ToolProfile:         ToolProfileFocusedInspection,
			Reason:              "filesystem-inspection turn retains inspection tools even when phrased as a short conversational continuation",
		}
	case synthesis.Intent == "question" &&
		turntext.LooksLikeDerivableDirectFactQuestion(content):
		return TurnEnvelopePolicy{
			Weight:        TurnWeightLight,
			ContextBudget: s.Conversational.ContextBudget, MaxTools: s.Conversational.MaxTools,
			AllowRetrieval:         false,
			LightweightToolSurface: true,
			AllowRetryExpansion:    true,
			Reason:                 "derivable direct-fact questions should stay on a minimal no-retrieval envelope",
		}
	case synthesis.Complexity == "simple" &&
		(synthesis.Intent == "conversational" || synthesis.Intent == "general") &&
		words <= 24 &&
		!turntext.HasOptionalWriteClause(sig.lower):
		return TurnEnvelopePolicy{
			Weight:        TurnWeightLight,
			ContextBudget: s.Conversational.ContextBudget, MaxTools: s.Conversational.MaxTools,
			AllowRetrieval:         false,
			LightweightToolSurface: true,
			AllowRetryExpansion:    true,
			Reason:                 "simple conversational turn should start with a minimal envelope",
		}
	default:
		env := s.Standard
		if sessionTurns <= s.EarlySessionTurns {
			env = s.StandardEarly
		}
		return TurnEnvelopePolicy{
			Weight:        TurnWeightStandard,
			ContextBudget: env.ContextBudget, MaxTools: env.MaxTools,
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
			Weight:        TurnWeightStandard,
			ContextBudget: p.envelopes().Widened.ContextBudget, MaxTools: p.envelopes().Widened.MaxTools,
			AllowRetrieval:      true,
			AllowRetryExpansion: false,
			WidenedSurface:      true,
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
	if p.HasFocusedToolProfile() || p.MaxTools > 0 {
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

// AllowsToolSurfaceWiden reports whether this is a NARROW per-turn tool surface — a
// light budget, a focused admission profile, or a tool cap — that can be widened when
// the model deliberately reaches for a real registered tool the surface withheld. A
// full default surface already exposes every tool, so there is nothing to widen.
func (p TurnEnvelopePolicy) AllowsToolSurfaceWiden() bool {
	return p.Weight == TurnWeightLight || p.HasFocusedToolProfile() || p.MaxTools > 0
}

// HasFocusedToolProfile reports whether a focused admission profile is set. The zero
// value ("") and ToolProfileDefault both mean "no focused restriction" (full surface).
func (p TurnEnvelopePolicy) HasFocusedToolProfile() bool {
	return p.ToolProfile != "" && p.ToolProfile != ToolProfileDefault
}

func ShouldKeepSocialTurnAmbientContextMinimal(policy TurnEnvelopePolicy, synthesis tasksynth.TaskSynthesis) bool {
	return policy.Weight == TurnWeightLight && synthesis.Intent == "conversational"
}

// focusedTurnPolicy resolves the focused/specific tool-envelope routes
// (context-setting, delegation, web, scheduling, authoring, inspection, and
// direct-execution cases). matched=false means none applied and the caller
// falls through to the adaptive weight tiers. Extracted verbatim from
// DeriveTurnEnvelopePolicyClassified (~120-line function cap).
func focusedTurnPolicy(sig turnPolicySignals, synthesis tasksynth.TaskSynthesis, content string, s core.TurnEnvelopesConfig) (TurnEnvelopePolicy, bool) {
	lower := sig.lower
	requiresWebRead := sig.requiresWebRead
	requiresWebSourceAuthoring := sig.requiresWebSourceAuthoring
	requiresMemoryBackedAction := sig.requiresMemoryBackedAction
	requiresSubagentDelegation := sig.requiresSubagentDelegation
	synthesisDelegation := synthesisRequestsDelegation(synthesis)
	switch {
	case turntext.IsContextSettingOnlyTurn(lower):
		return policyTrue(TurnEnvelopePolicy{
			Weight:        TurnWeightLight,
			ContextBudget: s.ContextSetting.ContextBudget, MaxTools: s.ContextSetting.MaxTools,
			AllowRetrieval:         false,
			LightweightToolSurface: true,
			AllowRetryExpansion:    true,
			Reason:                 "context-setting alias definition should not expose mutating action tools",
		})
	case requiresSubagentDelegation:
		// Must precede the web-read/authoring branches: a delegation request that
		// merely mentions a "research report" would otherwise route to a web-read
		// envelope whose per-turn filter strips every orchestration tool, leaving
		// the model unable to delegate and thrashing to reload dropped tools.
		// The keyword signal keeps the tools on the surface for subagent-related
		// turns; the planner semantic decision is what REQUIRES delegation evidence.
		return policyTrue(TurnEnvelopePolicy{
			Weight:        TurnWeightStandard,
			ContextBudget: s.Delegation.ContextBudget, MaxTools: s.Delegation.MaxTools,
			AllowRetrieval:      synthesis.RetrievalNeeded,
			AllowRetryExpansion: true,
			// RequireDelegation keys on the planner semantic decision, not a phrase
			// match: a capability question about subagents shares this profile (tools
			// stay available) but the planner marks it execute_directly, so it is not
			// forced to delegate. A genuine delegation plan, in any phrasing, is.
			RequireDelegation: synthesisDelegation,
			ToolProfile:       ToolProfileFocusedDelegation,
			Reason:            "explicit sub-agent delegation should retain orchestration tools",
		})
	case requiresWebSourceAuthoring:
		return policyTrue(TurnEnvelopePolicy{
			Weight:        TurnWeightStandard,
			ContextBudget: s.AnalysisAuthoring.ContextBudget, MaxTools: s.AnalysisAuthoring.MaxTools,
			AllowRetrieval:       synthesis.RetrievalNeeded,
			AllowRetryExpansion:  true,
			RequireArtifactWrite: true,
			ToolProfile:          ToolProfileFocusedAnalysisAuthoring,
			Reason:               "web-sourced artifact authoring should retain both source-read and artifact-write tools",
		})
	case requiresWebRead:
		return policyTrue(TurnEnvelopePolicy{
			Weight:        TurnWeightStandard,
			ContextBudget: s.WebRead.ContextBudget, MaxTools: s.WebRead.MaxTools,
			AllowRetrieval:      false,
			AllowRetryExpansion: true,
			ToolProfile:         ToolProfileFocusedWebRead,
			Reason:              "public web/browser request should use a focused web-read tool envelope",
		})
	case requiresMemoryBackedAction:
		return policyTrue(TurnEnvelopePolicy{
			Weight:        TurnWeightStandard,
			ContextBudget: s.MemoryAction.ContextBudget, MaxTools: s.MemoryAction.MaxTools,
			AllowRetrieval:      true,
			AllowRetryExpansion: true,
			ToolProfile:         ToolProfileFocusedMemoryAction,
			Reason:              "memory-backed proactive action should use focused memory and runtime evidence",
		})
	}
	if policy, ok := focusedExecutionTurnPolicy(sig, synthesis, content, s); ok {
		return policy, true
	}
	return TurnEnvelopePolicy{}, false
}

func policyTrue(p TurnEnvelopePolicy) (TurnEnvelopePolicy, bool) { return p, true }

// focusedExecutionTurnPolicy resolves the source-code, scheduling, and
// authoring-execution focused routes. matched=false falls through to the
// adaptive tiers. Extracted verbatim from focusedTurnPolicy (~120-line cap).
func focusedExecutionTurnPolicy(sig turnPolicySignals, synthesis tasksynth.TaskSynthesis, content string, s core.TurnEnvelopesConfig) (TurnEnvelopePolicy, bool) {
	requiresArtifactWrite := sig.requiresArtifactWrite
	requiresInspection := sig.requiresInspection
	requiresAnalysisAuthoring := sig.requiresAnalysisAuthoring
	requiresScheduling := sig.requiresScheduling
	switch {
	case synthesis.Intent == "task" &&
		synthesis.PlannedAction == "execute_directly" &&
		turntext.LooksLikeSourceBackedCodeTask(content):
		return policyTrue(TurnEnvelopePolicy{
			Weight:        TurnWeightStandard,
			ContextBudget: s.SourceCode.ContextBudget, MaxTools: s.SourceCode.MaxTools,
			AllowRetrieval:      synthesis.RetrievalNeeded,
			AllowRetryExpansion: true,
			ToolProfile:         ToolProfileFocusedSourceCode,
			Reason:              "source-backed code surgery should stay on a repo-grounded focused execution envelope",
		})
	case synthesis.PlannedAction == "execute_directly" && requiresScheduling:
		return policyTrue(TurnEnvelopePolicy{
			Weight:        TurnWeightStandard,
			ContextBudget: s.Scheduling.ContextBudget, MaxTools: s.Scheduling.MaxTools,
			AllowRetrieval:      false,
			AllowRetryExpansion: true,
			ToolProfile:         ToolProfileFocusedScheduling,
			Reason:              "direct scheduling should stay on a focused scheduling envelope",
		})
	case requiresAnalysisAuthoring:
		// Inspection-backed authoring (read sources, then write an artifact) must
		// retain BOTH read and write tools regardless of how synthesis labeled the
		// intent. Previously only the synthesis.Intent=="task" branch below set this;
		// a turn classified general/conversational lost the contract.
		return policyTrue(TurnEnvelopePolicy{
			Weight:        TurnWeightStandard,
			ContextBudget: s.AnalysisAuthoring.ContextBudget, MaxTools: s.AnalysisAuthoring.MaxTools,
			AllowRetrieval:       synthesis.RetrievalNeeded,
			AllowRetryExpansion:  true,
			RequireArtifactWrite: true,
			ToolProfile:          ToolProfileFocusedAnalysisAuthoring,
			Reason:               "inspection-backed artifact authoring retains source-read and artifact-write tools regardless of classified intent",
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
			Weight:        TurnWeightStandard,
			ContextBudget: s.ArtifactWrite.ContextBudget, MaxTools: s.ArtifactWrite.MaxTools,
			AllowRetrieval:       synthesis.RetrievalNeeded,
			AllowRetryExpansion:  true,
			RequireArtifactWrite: true,
			ToolProfile:          toolProfileForTurn(true),
			Reason:               "artifact-write turn retains its write tool even when classified as a non-task turn",
		})
	case synthesis.Intent == "task" &&
		synthesis.PlannedAction == "execute_directly" &&
		(synthesis.Complexity == "simple" || requiresArtifactWrite || requiresInspection || requiresAnalysisAuthoring):
		profile := toolProfileForTurn(requiresArtifactWrite)
		env := s.DirectExecution
		if requiresAnalysisAuthoring {
			profile = ToolProfileFocusedAnalysisAuthoring
			env = s.AnalysisAuthoring
		} else if !requiresArtifactWrite && requiresInspection {
			profile = ToolProfileFocusedInspection
		}
		return policyTrue(TurnEnvelopePolicy{
			Weight:        TurnWeightStandard,
			ContextBudget: env.ContextBudget, MaxTools: env.MaxTools,
			AllowRetrieval:       synthesis.RetrievalNeeded,
			AllowRetryExpansion:  true,
			RequireArtifactWrite: requiresArtifactWrite,
			ForbidArtifactWrite:  sig.forbidArtifactWrite,
			ToolProfile:          profile,
			Reason:               directExecutionPolicyReason(requiresArtifactWrite, requiresInspection, requiresAnalysisAuthoring),
		})
	}
	return TurnEnvelopePolicy{}, false
}

// DefaultTokenBudget is the target context window size in tokens for compaction.
const DefaultTokenBudget = 8192
