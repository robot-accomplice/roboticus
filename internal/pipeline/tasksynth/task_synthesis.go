package tasksynth

import (
	"roboticus/internal/pipeline/artifacts"
	"roboticus/internal/pipeline/classify"
	"roboticus/internal/pipeline/turntext"
	"strings"

	"github.com/rs/zerolog/log"
)

// TaskSynthesis holds the result of task state analysis, matching Rust's
// synthesize_task_state output. Used by the pipeline to make routing and
// delegation decisions.
type TaskSynthesis struct {
	Intent                    string   // Classified intent ("question", "task", "conversational")
	Complexity                string   // "simple", "moderate", "complex", "specialist"
	PlannedAction             string   // "execute_directly", "delegate_to_specialist", "compose_subagent"
	Confidence                float64  // Planner confidence 0–1
	RetrievalNeeded           bool     // Whether memory retrieval is beneficial
	RetrievalReason           string   // Why memory retrieval was selected
	ProceduralUncertainty     bool     // Whether the framework is uncertain how to carry out the task
	UnmatchedCapabilityTokens []string // Prompt words of 4+ letters that match no skill name. Not skill names.
	CapabilityFit             float64  // 0–1 ratio of available capability coverage
}

// SynthesizeTaskState performs intent classification, complexity analysis, and
// planner action selection. Matches Rust's synthesize_task_state + plan().
//
// This is a heuristic implementation — Rust uses a semantic classifier backed
// by an LLM call, but the Go version uses keyword-based classification to avoid
// adding inference latency to every turn. The classification accuracy is
// comparable for the common cases.
func SynthesizeTaskState(content string, sessionTurns int, agentSkills []string) TaskSynthesis {
	return SynthesizeTaskStateClassified(content, sessionTurns, agentSkills, classify.TurnClassification{})
}

// SynthesizeTaskStateClassified is SynthesizeTaskState with the turn's embedding
// classification: decisive intent margins rescue classifyIntent's weak
// fallthrough defaults (marker-less short imperatives no longer land in social
// Conversation Mode). A zero TurnClassification degrades to the lexical-only
// behavior.
func SynthesizeTaskStateClassified(content string, sessionTurns int, agentSkills []string, cl classify.TurnClassification) TaskSynthesis {
	intent := classifyIntent(content, cl)
	complexity := classifyComplexity(content, sessionTurns)
	capTokens := capabilityTokens(content)
	fit, missing := matchCapabilities(capTokens, agentSkills)

	action := "execute_directly"
	confidence := 0.8

	// Delegation heuristic (mirrors Rust's planner logic).
	if complexity == "complex" || complexity == "specialist" {
		if fit < 0.3 && len(missing) > 0 {
			action = "compose_subagent"
			confidence = 0.6
		} else if fit < 0.7 {
			action = "delegate_to_specialist"
			confidence = 0.65
		}
	}
	if turntext.LooksLikeFocusedInspectionTurn(content, cl.LeansInspection()) ||
		turntext.LooksLikeInspectionBackedArtifactAuthoring(content, cl) ||
		turntext.LooksLikeSourceBackedCodeTask(content) {
		action = "execute_directly"
		if confidence < 0.8 {
			confidence = 0.8
		}
	}

	// Retrieval decision: action turns only pull memory when there is an
	// explicit continuity/context signal. Simple direct tasks should not widen
	// into memory-bearing autonomous turns by intent label alone.
	retrievalNeeded, retrievalReason, proceduralUncertainty := shouldRetrieveForTurn(intent, content, sessionTurns, fit, missing, action, complexity, cl)

	result := TaskSynthesis{
		Intent:                    intent,
		Complexity:                complexity,
		PlannedAction:             action,
		Confidence:                confidence,
		RetrievalNeeded:           retrievalNeeded,
		RetrievalReason:           retrievalReason,
		ProceduralUncertainty:     proceduralUncertainty,
		UnmatchedCapabilityTokens: missing,
		CapabilityFit:             fit,
	}

	log.Debug().
		Str("intent", intent).
		Str("complexity", complexity).
		Str("action", action).
		Float64("confidence", confidence).
		Float64("capability_fit", fit).
		Bool("retrieval", retrievalNeeded).
		Bool("procedural_uncertainty", proceduralUncertainty).
		Str("retrieval_reason", retrievalReason).
		Msg("task state synthesized")

	return result
}

func shouldRetrieveForTurn(intent, content string, sessionTurns int, capabilityFit float64, unmatchedTokens []string, plannedAction, complexity string, cl classify.TurnClassification) (bool, string, bool) {
	lower := strings.ToLower(content)
	proceduralUncertainty := appliedLearningHelpful(intent, content, lower, capabilityFit, unmatchedTokens, plannedAction, complexity, cl.LeansScheduling(), cl.LeansArtifactWrite())

	if turntext.LooksLikePublicWebReadTurn(content, cl.LeansLiveWeb()) {
		return false, "none", false
	}

	if turntext.LooksLikeSourceBackedCodeTask(content) {
		return false, "none", false
	}

	if turntext.LooksLikeInspectionBackedArtifactAuthoring(content, cl) {
		return false, "none", proceduralUncertainty
	}

	if turntext.LooksLikeFocusedInspectionTurn(content, cl.LeansInspection()) {
		return false, "none", proceduralUncertainty
	}

	if turntext.LooksLikeDerivableDirectFactQuestion(content) {
		return false, "none", false
	}

	if intent == "question" || (intent != "conversational" && strings.HasSuffix(strings.TrimSpace(content), "?")) {
		// Pure general-knowledge questions are answerable from the model's own
		// world knowledge. Routing them into memory recall makes an empty store
		// deflect with a false capability denial ("I don't have any stored
		// information ..."), the v1.4.1 fidelity regression. Genuine recall
		// questions (referencing what the user stored or told the agent) still
		// fall through to retrieval, including on turn 1 of a new session even
		// when the intent head abstains or leans "task" (GitHub #36 / F11).
		if cl.LeansGeneralKnowledge() || turntext.LooksLikeGeneralKnowledgeQuestion(content) {
			return false, "none", false
		}
		return true, "question_default", proceduralUncertainty
	}

	if intent == "task" {
		if schedulingAliasNeedsContinuity(lower, sessionTurns, cl.LeansScheduling()) {
			return true, "scheduling_alias_continuity", false
		}
		if cl.LeansMemoryBackedAction() {
			return true, "semantic_memory_backed_action", proceduralUncertainty
		}
		if taskNeedsPriorContext(lower) || taskNeedsEvidence(lower) {
			return true, "continuity_or_evidence", proceduralUncertainty
		}
		// Floor plus extend. The lexical predicates above decide YES on their own and
		// are unchanged. The head only EXTENDS to the elliptical continuations they
		// miss. Measured: both predicates score 0/10 on turnTopicContinuationHeldOut,
		// the repository corpus of genuine continuation turns, because they match the
		// VOCABULARY of continuity while a real continuation turn names nothing.
		//
		// The head never vetoes, so an unclassified turn keeps today's behaviour. It is
		// gated on sessionTurns > 1 because turn 1 has no prior thread for the head to
		// be right about, and the head reads text only. schedulingAliasNeedsContinuity
		// above carries the same guard for the same reason.
		//
		// Its own reason string keeps the two layers separable in the trace.
		if sessionTurns > 1 && cl.LeansPriorContext() {
			return true, "semantic_continuity", proceduralUncertainty
		}
		if proceduralUncertainty {
			return true, "applied_learning_uncertainty", true
		}
	}

	if sessionTurns > 3 {
		if cl.LeansPriorContext() {
			return true, "semantic_session_continuity", proceduralUncertainty
		}
		if !cl.Classified && turnCarriesContinuityCue(lower) {
			return true, "session_continuity", proceduralUncertainty
		}
	}

	return false, "none", proceduralUncertainty
}

func appliedLearningHelpful(intent, content, lower string, capabilityFit float64, unmatchedTokens []string, plannedAction, complexity string, leansScheduling, leansArtifactWrite bool) bool {
	if intent != "task" {
		return false
	}
	if leansScheduling || leansArtifactWrite {
		return false
	}
	if len(artifacts.ParseExpectedArtifactSpecs(content)) > 0 {
		return false
	}
	if turntext.LooksLikeBoundedAuthoringTask(lower) {
		return false
	}
	if HasProceduralLearningCue(lower) {
		return true
	}
	if plannedAction != "execute_directly" {
		return false
	}
	if capabilityFit >= 0.45 {
		return false
	}
	if complexity == "moderate" || complexity == "complex" || complexity == "specialist" {
		return true
	}
	return len(unmatchedTokens) >= 2
}

func schedulingAliasNeedsContinuity(lower string, sessionTurns int, leansScheduling bool) bool {
	if sessionTurns <= 1 || !leansScheduling {
		return false
	}
	explicitScheduleMarkers := []string{
		"cron", "every ", "minute", "minutes", "hour", "hours",
		"daily", "weekly", "monthly", "*/", "0 ",
	}
	if turntext.ContainsAnyMarker(lower, explicitScheduleMarkers) {
		return false
	}
	aliasMarkers := []string{
		"quiet ticker", "ticker", "the reminder", "that reminder", "that job",
	}
	return turntext.ContainsAnyMarker(lower, aliasMarkers)
}

// HasProceduralLearningCue reports whether the lower-cased turn asks how to do
// something or names a procedure (a runbook, a playbook, a workflow). Perception
// reads it too.
func HasProceduralLearningCue(lower string) bool {
	proceduralMarkers := []string{
		"how do i", "how to", "steps to", "procedure", "runbook",
		"playbook", "workflow", "process for",
	}
	return turntext.ContainsAnyMarker(lower, proceduralMarkers)
}

func taskNeedsPriorContext(lower string) bool {
	if turntext.LooksLikeMemoryBackedActionTask(lower) {
		return true
	}
	contextMarkers := []string{
		"previous", "earlier", "existing", "current", "continue", "follow up", "follow-up",
		"we discussed", "as before", "same as", "based on", "from the session", "in the session",
		"remember", "context", "history", "prior", "last time", "again",
		"update", "revise", "modify", "edit", "append", "resume",
	}
	for _, marker := range contextMarkers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func taskNeedsEvidence(lower string) bool {
	evidenceMarkers := []string{
		"report", "analysis", "analyze", "explain", "identify",
		"root cause", "affected", "which systems", "what happened",
		"why this happened", "summarize", "summary", "investigate",
	}
	for _, marker := range evidenceMarkers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func turnCarriesContinuityCue(lower string) bool {
	cues := []string{
		"previous", "earlier", "we discussed", "as before", "same as",
		"continue", "follow up", "follow-up", "remember", "history",
		"context", "last time", "resume",
	}
	for _, cue := range cues {
		if strings.Contains(lower, cue) {
			return true
		}
	}
	return false
}
