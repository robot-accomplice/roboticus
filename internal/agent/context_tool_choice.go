// Code organization: part of package agent, split from context.go (500-line cap).
//
// This file decides WHETHER THE MODEL IS FORCED to call a tool on this inference, and which
// llm intent class the turn carries. That is tool-choice POLICY, read off the session's guard
// and classifier state; context.go assembles the request itself. The two were together only
// because BuildRequest is the one caller, and neither function is a ContextBuilder method.
package agent

import (
	"strings"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
)

func requiredToolChoice(session *Session, tools []llm.ToolDef) llm.ToolChoice {
	if session == nil {
		return ""
	}
	// One-shot escalation: a guard retry detected the model narrating an action
	// instead of calling a tool, OR the turn classifier marked the turn tool-grounded
	// up front. Force tool_choice=required so weaker/non-thinking models actually call
	// a tool this inference instead of describing one. Consume unconditionally (even
	// with no tools) so a proactively-armed flag can never leak to a later turn; only
	// return required when a tool surface actually exists.
	forced := session.ConsumeForceToolCall()
	if len(tools) == 0 {
		return ""
	}
	if forced {
		return llm.ToolChoiceRequired
	}
	required := session.RequiredActionEvidence()
	if len(required) == 0 {
		if session.NoToolsForTurn() {
			return llm.ToolChoiceNone
		}
		return ""
	}
	requiredClasses := make(map[agenttools.OperationClass]struct{}, len(required))
	for _, item := range required {
		class := agenttools.OperationClass(strings.TrimSpace(item))
		if class == "" || class == agenttools.OperationUnknown {
			continue
		}
		// A met obligation stops forcing. Forcing again after the tool returned proof leaves the
		// model no legal final answer: a provider that honours "required" then fails the turn
		// ("ignored tool_choice=required"). Recorded on vince bench turn c24fc38c (recall_memory
		// succeeded, follow-up still forced).
		if requiredActionProofPresent(session, string(class)) {
			continue
		}
		requiredClasses[class] = struct{}{}
	}
	if len(requiredClasses) == 0 {
		return ""
	}
	for _, def := range tools {
		if _, ok := requiredClasses[agenttools.OperationClassForName(def.Function.Name)]; ok {
			return llm.ToolChoiceRequired
		}
	}
	return ""
}

func llmIntentClassForSession(session *Session) string {
	if session == nil {
		return ""
	}
	switch strings.TrimSpace(strings.ToLower(session.TaskIntent())) {
	case "conversational", "creative":
		return llm.IntentConversation.String()
	case "code":
		return llm.IntentCoding.String()
	case "task":
		return llm.IntentToolUse.String()
	case "question":
		return llm.IntentExecution.String()
	default:
		return ""
	}
}
