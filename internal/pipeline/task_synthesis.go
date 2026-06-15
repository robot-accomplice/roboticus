package pipeline

import (
	"strings"

	"github.com/rs/zerolog/log"
)

// TaskSynthesis holds the result of task state analysis, matching Rust's
// synthesize_task_state output. Used by the pipeline to make routing and
// delegation decisions.
type TaskSynthesis struct {
	Intent                string   // Classified intent (e.g., "question", "task", "creative", "code")
	Complexity            string   // "simple", "moderate", "complex", "specialist"
	PlannedAction         string   // "execute_directly", "delegate_to_specialist", "compose_subagent"
	Confidence            float64  // Planner confidence 0–1
	RetrievalNeeded       bool     // Whether memory retrieval is beneficial
	RetrievalReason       string   // Why memory retrieval was selected
	ProceduralUncertainty bool     // Whether the framework is uncertain how to carry out the task
	MissingSkills         []string // Capabilities not covered by registered skills
	CapabilityFit         float64  // 0–1 ratio of available capability coverage
}

// SynthesizeTaskState performs intent classification, complexity analysis, and
// planner action selection. Matches Rust's synthesize_task_state + plan().
//
// This is a heuristic implementation — Rust uses a semantic classifier backed
// by an LLM call, but the Go version uses keyword-based classification to avoid
// adding inference latency to every turn. The classification accuracy is
// comparable for the common cases.
func SynthesizeTaskState(content string, sessionTurns int, agentSkills []string) TaskSynthesis {
	return SynthesizeTaskStateClassified(content, sessionTurns, agentSkills, TurnClassification{})
}

// SynthesizeTaskStateClassified is SynthesizeTaskState with the turn's embedding
// classification: decisive intent margins rescue classifyIntent's weak
// fallthrough defaults (marker-less short imperatives no longer land in social
// Conversation Mode). A zero TurnClassification degrades to the lexical-only
// behavior.
func SynthesizeTaskStateClassified(content string, sessionTurns int, agentSkills []string, cl TurnClassification) TaskSynthesis {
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
	if looksLikeFocusedInspectionTurn(content) ||
		looksLikeInspectionBackedArtifactAuthoring(content) ||
		looksLikeSourceBackedCodeTask(content) {
		action = "execute_directly"
		if confidence < 0.8 {
			confidence = 0.8
		}
	}

	// Retrieval decision: action turns only pull memory when there is an
	// explicit continuity/context signal. Simple direct tasks should not widen
	// into memory-bearing autonomous turns by intent label alone.
	retrievalNeeded, retrievalReason, proceduralUncertainty := shouldRetrieveForTurn(intent, content, sessionTurns, fit, missing, action, complexity)

	result := TaskSynthesis{
		Intent:                intent,
		Complexity:            complexity,
		PlannedAction:         action,
		Confidence:            confidence,
		RetrievalNeeded:       retrievalNeeded,
		RetrievalReason:       retrievalReason,
		ProceduralUncertainty: proceduralUncertainty,
		MissingSkills:         missing,
		CapabilityFit:         fit,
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

func shouldRetrieveForTurn(intent, content string, sessionTurns int, capabilityFit float64, missingSkills []string, plannedAction, complexity string) (bool, string, bool) {
	lower := strings.ToLower(content)
	proceduralUncertainty := appliedLearningHelpful(intent, content, lower, capabilityFit, missingSkills, plannedAction, complexity)

	if looksLikePublicWebReadTurn(content) {
		return false, "none", false
	}

	if looksLikeSourceBackedCodeTask(content) {
		return false, "none", false
	}

	if looksLikeInspectionBackedArtifactAuthoring(content) {
		return false, "none", proceduralUncertainty
	}

	if looksLikeFocusedInspectionTurn(content) {
		return false, "none", proceduralUncertainty
	}

	if looksLikeDerivableDirectFactQuestion(content) {
		return false, "none", false
	}

	if intent == "question" {
		return true, "question_default", proceduralUncertainty
	}

	if intent == "task" || intent == "code" {
		if schedulingAliasNeedsContinuity(lower, sessionTurns) {
			return true, "scheduling_alias_continuity", false
		}
		if taskNeedsPriorContext(lower) || taskNeedsEvidence(lower) {
			return true, "continuity_or_evidence", proceduralUncertainty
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

func appliedLearningHelpful(intent, content, lower string, capabilityFit float64, missingSkills []string, plannedAction, complexity string) bool {
	if intent != "task" && intent != "code" {
		return false
	}
	if looksLikeSchedulingTask(lower) {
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
	return len(missingSkills) >= 2
}

func schedulingAliasNeedsContinuity(lower string, sessionTurns int) bool {
	if sessionTurns <= 1 || !looksLikeSchedulingTask(lower) {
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
