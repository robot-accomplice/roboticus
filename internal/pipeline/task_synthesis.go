package pipeline

import (
	"kopos/internal/pipeline/classify"
	"strings"

	"github.com/rs/zerolog/log"
)

// TaskSynthesis holds the result of task state analysis, matching Rust's
// synthesize_task_state output. Used by the pipeline to make routing and
// delegation decisions.
type TaskSynthesis struct {
	Intent                    string   // Classified intent (e.g., "question", "task", "creative", "code")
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
	if looksLikeFocusedInspectionTurn(content, cl.LeansInspection()) ||
		looksLikeInspectionBackedArtifactAuthoring(content, cl) ||
		looksLikeSourceBackedCodeTask(content) {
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
	proceduralUncertainty := appliedLearningHelpful(intent, content, lower, capabilityFit, unmatchedTokens, plannedAction, complexity, cl.LeansScheduling())

	if looksLikePublicWebReadTurn(content, cl.LeansLiveWeb()) {
		return false, "none", false
	}

	if looksLikeSourceBackedCodeTask(content) {
		return false, "none", false
	}

	if looksLikeInspectionBackedArtifactAuthoring(content, cl) {
		return false, "none", proceduralUncertainty
	}

	if looksLikeFocusedInspectionTurn(content, cl.LeansInspection()) {
		return false, "none", proceduralUncertainty
	}

	if looksLikeDerivableDirectFactQuestion(content) {
		return false, "none", false
	}

	if intent == "question" {
		// Pure general-knowledge questions are answerable from the model's own
		// world knowledge. Routing them into memory recall makes an empty store
		// deflect with a false capability denial ("I don't have any stored
		// information ..."), the v1.4.1 fidelity regression. Genuine recall
		// questions (referencing what the user stored or told the agent) still
		// fall through to retrieval.
		if looksLikeGeneralKnowledgeQuestion(content) {
			return false, "none", false
		}
		return true, "question_default", proceduralUncertainty
	}

	if intent == "task" || intent == "code" {
		if schedulingAliasNeedsContinuity(lower, sessionTurns, cl.LeansScheduling()) {
			return true, "scheduling_alias_continuity", false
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

	if sessionTurns > 3 && turnCarriesContinuityCue(lower) {
		return true, "session_continuity", proceduralUncertainty
	}

	return false, "none", proceduralUncertainty
}

func appliedLearningHelpful(intent, content, lower string, capabilityFit float64, unmatchedTokens []string, plannedAction, complexity string, leansScheduling bool) bool {
	if intent != "task" && intent != "code" {
		return false
	}
	if leansScheduling {
		return false
	}
	if len(ParseExpectedArtifactSpecs(content)) > 0 {
		return false
	}
	if looksLikeBoundedAuthoringTask(lower) {
		return false
	}
	if hasProceduralLearningCue(lower) {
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
	if containsAnyMarker(lower, explicitScheduleMarkers) {
		return false
	}
	aliasMarkers := []string{
		"quiet ticker", "ticker", "the reminder", "that reminder", "that job",
	}
	return containsAnyMarker(lower, aliasMarkers)
}

func hasProceduralLearningCue(lower string) bool {
	proceduralMarkers := []string{
		"how do i", "how to", "steps to", "procedure", "runbook",
		"playbook", "workflow", "process for",
	}
	return containsAnyMarker(lower, proceduralMarkers)
}

func taskNeedsPriorContext(lower string) bool {
	if looksLikeMemoryBackedActionTask(lower) {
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

func looksLikeMemoryBackedActionTask(lower string) bool {
	return containsAnyMarker(lower, []string{"review your memories", "review my memories", "check your memories", "search your memories"}) ||
		(containsAnyMarker(lower, []string{"memory", "memories"}) &&
			containsAnyMarker(lower, []string{"proactive action", "proactive", "without requiring substantial input", "without asking"}))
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

func looksLikeDerivableDirectFactQuestion(content string) bool {
	lower := strings.ToLower(strings.TrimSpace(content))
	return looksLikeTimeQuestion(lower) || looksLikeSimpleArithmeticQuestion(lower) || looksLikeLanguageRuntimeFactQuestion(lower)
}

func looksLikeTimeQuestion(lower string) bool {
	timeMarkers := []string{
		"what time is it",
		"current time",
		"time is it",
		"what's the time",
		"what is today's date",
		"what day is it",
	}
	return containsAnyMarker(lower, timeMarkers)
}

func looksLikeSimpleArithmeticQuestion(lower string) bool {
	if strings.Contains(lower, "what is 2 + 2") || strings.Contains(lower, "what's 2 + 2") {
		return true
	}
	if strings.Contains(lower, "return only the number") || strings.Contains(lower, "reply only with the number") {
		for _, op := range []string{"+", "-", "*", "/"} {
			if strings.Contains(lower, op) {
				return true
			}
		}
	}
	return false
}

// looksLikeGeneralKnowledgeQuestion reports whether a question is answerable from
// the model's own world knowledge: a conceptual "why/how/explain" question with no
// reference to the user's own stored facts or the session's history. These must
// answer from model knowledge rather than routing into memory recall, which
// deflects with a false capability denial on empty memory. The user/session-context
// guard keeps genuine recall questions ("what did I tell you to remember?", "how
// does the access code I gave you work?") on the retrieval path.
func looksLikeGeneralKnowledgeQuestion(content string) bool {
	lower := strings.ToLower(strings.TrimSpace(content))
	if !hasConceptualExplanationShape(lower) {
		return false
	}
	return !referencesUserOrSessionContext(lower)
}

func hasConceptualExplanationShape(lower string) bool {
	conceptualMarkers := []string{
		"explain", "why do", "why does", "why is", "why are", "why can",
		"how do", "how does", "how is", "how are", "how can", "how would",
		"difference between", "what is the purpose of", "what causes",
		"what does it mean", "describe how", "describe why",
	}
	return containsAnyMarker(lower, conceptualMarkers)
}

// referencesUserOrSessionContext reports whether a question points at the user's
// own stored facts or the conversation's history — the signal that the answer
// lives in memory, not the model's world knowledge. Bare assistant-addressee
// "you" ("can you explain ...") is deliberately excluded; only recall
// collocations ("you told me", "did you tell") and first-person/possessive
// references count.
func referencesUserOrSessionContext(lower string) bool {
	recallMarkers := []string{
		"remember", "recall",
		"you told me", "you said", "you mentioned", "you noted",
		"you stored", "you saved", "did you tell", "you already",
		"i told you", "i already told", "did i tell", "what did i", "have i told",
		"i mentioned", "i gave you", "i gave", "i shared",
		"we discussed", "we discuss", "we talked", "we agreed", "we established",
		"earlier", "last time", "previously", "as before", "same as before",
		"my", "mine",
	}
	return containsAnyMarker(lower, recallMarkers)
}

func looksLikeLanguageRuntimeFactQuestion(lower string) bool {
	runtimeMarkers := []string{
		"in go, what does",
		"in go what does",
		"in python, what does",
		"in python what does",
		"in javascript, what does",
		"in javascript what does",
		"in rust, what does",
		"in rust what does",
		"what does `len(",
		"what does len(",
		"when the slice is nil",
	}
	if !containsAnyMarker(lower, runtimeMarkers) {
		return false
	}
	return strings.Contains(lower, "return")
}
