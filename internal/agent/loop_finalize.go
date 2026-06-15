// Code organization: part of package agent, split from loop.go by responsibility to honor the ~500-line cap.
package agent

import (
	"fmt"
	"strings"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
)

func (l *Loop) finalizeContent(session *Session) string {
	content := session.LastAssistantContent()
	if strings.TrimSpace(content) == "" {
		content = l.synthesizeFromToolResults(session)
	}
	return content
}

// synthesizeFromToolResults creates a response summary when the LLM returns
// empty after tool execution. Matches Rust's fallback synthesis.
func (l *Loop) synthesizeFromToolResults(session *Session) string {
	msgs := session.Messages()
	var toolMsgs []llm.Message
	for i := len(msgs) - 1; i >= 0 && len(toolMsgs) < 5; i-- {
		if msgs[i].Role == "tool" {
			toolMsgs = append(toolMsgs, msgs[i])
		}
	}
	if len(toolMsgs) == 0 {
		return session.LastAssistantContent()
	}
	for i, j := 0, len(toolMsgs)-1; i < j; i, j = i+1, j-1 {
		toolMsgs[i], toolMsgs[j] = toolMsgs[j], toolMsgs[i]
	}
	if blocker := synthesizeArtifactWriteBlock(toolMsgs); blocker != "" {
		return blocker
	}
	toolResults := make([]string, 0, len(toolMsgs))
	for _, msg := range toolMsgs {
		summary := msg.Content
		if agenttools.OperationClassForName(msg.Name) == agenttools.OperationWebRead &&
			agenttools.WebReadOutputHasOnlyTransportStatus(summary) {
			continue
		}
		if len(summary) > 200 {
			summary = summary[:200] + "..."
		}
		toolResults = append(toolResults, summary)
	}
	var sb strings.Builder
	for _, r := range toolResults {
		if sb.Len() > 0 {
			sb.WriteString("\n")
		}
		sb.WriteString(r)
	}
	return sb.String()
}

func synthesizeArtifactWriteBlock(toolMsgs []llm.Message) string {
	if len(toolMsgs) == 0 {
		return ""
	}
	var reasons []string
	sawArtifactFailure := false
	sawArtifactSuccess := false
	for _, msg := range toolMsgs {
		if !agenttools.WritesPersistentArtifact(strings.TrimSpace(msg.Name)) {
			continue
		}
		content := strings.TrimSpace(msg.Content)
		if strings.HasPrefix(content, "Error:") {
			sawArtifactFailure = true
			reason := strings.TrimSpace(strings.TrimPrefix(content, "Error:"))
			reason = strings.TrimSpace(strings.TrimPrefix(reason, "error:"))
			if reason != "" {
				reasons = append(reasons, reason)
			}
			continue
		}
		sawArtifactSuccess = true
	}
	if !sawArtifactFailure || sawArtifactSuccess {
		return ""
	}
	reason := "the write tool reported a concrete blocker"
	if len(reasons) > 0 {
		reason = reasons[0]
	}
	return fmt.Sprintf("The requested artifact could not be created because %s. No verified write was completed.", reason)
}

func (l *Loop) synthesizeDeterministicPostToolFinalization(session *Session) string {
	if session == nil || toolResultCount(session) == 0 {
		return ""
	}
	prompt := lastUserContent(session)
	if prompt == "" {
		return ""
	}
	if content := synthesizeFileExistenceResult(prompt, session.Messages()); content != "" {
		return content
	}
	if content := synthesizeMemoryIntakeDispositionResult(prompt, session.Messages()); content != "" {
		return content
	}
	if content := synthesizeProactiveActionNoEvidenceResult(prompt, session.Messages()); content != "" {
		return content
	}
	if content := synthesizeWebReadCapabilityResult(prompt, session.Messages()); content != "" {
		return content
	}
	if content := synthesizeInspectionConfirmationResult(prompt, session.Messages()); content != "" {
		return content
	}
	return ""
}

func (l *Loop) synthesizeDeterministicPreModelFinalization(session *Session) string {
	if session == nil || toolResultCount(session) == 0 {
		return ""
	}
	prompt := lastUserContent(session)
	if prompt == "" {
		return ""
	}
	return synthesizeInspectionSelectionResult(prompt, session.Messages())
}

func lastUserContent(session *Session) string {
	if session == nil {
		return ""
	}
	msgs := session.Messages()
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			return strings.TrimSpace(msgs[i].Content)
		}
	}
	return ""
}
