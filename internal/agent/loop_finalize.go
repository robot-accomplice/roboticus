// Code organization: part of package agent, split from loop.go by responsibility to honor the ~500-line cap.
package agent

import (
	"context"
	"path/filepath"
	"slices"
	"strings"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
)

// finalizeContent returns the turn's reply. The model writes every reply: when this turn committed
// no readable answer, requestFinalReply asks the model once, tools off, to write it from the turn's
// record. With no usable reply it returns "", and the pipeline reports the turn as failed.
//
// WHY NO FRAMEWORK TEXT. This used to substitute its own text for a missing answer: raw tool output
// joined together (turn cf9d12b2, 2026-12-08, sent a 64-folder list as the reply), a refusal or HTTP
// failure sentence, or a fixed "I couldn't" notice. Those facts now reach the model as input
// (refusalNote, the tool results in the history) and the model states them.
//
// THIS TURN's answer, never an earlier one. LastAssistantContent() is turn-agnostic, so when nothing
// committed this turn it returned the PREVIOUS turn's reply and that shipped as the answer: recorded
// 2026-08-12, a request for a stored codename answered "4." from the preceding "what is 2+2?".
//
// THE ANSWER JUDGE THAT USED TO RUN HERE IS DELETED. It asked a second model whether the draft
// answered the request, and it was removed on 2026-11-24 after the recorded soaks showed it changing
// no delivered answer while costing roughly half of all inference (~3,100 draft_rejected_as_answer
// events across 15 behaviour soaks; zero of 253 rejections substituted different content on
// 2026-10-22). Do not bring it back without evidence of the same kind. The readability check in
// answerIsReadable is deterministic and costs nothing, and it stays.
func (l *Loop) finalizeContent(ctx context.Context, session *Session) string {
	content := session.AssistantContentForCurrentTurn()
	if cleaned, ok, _ := validateFinalReply(content); ok {
		return l.appendFileChangeStatusLine(cleaned, session)
	}
	if strings.TrimSpace(content) != "" {
		l.recordDraftRejectedAsAnswer(ctx, session, 0, content, dispositionReplacedByModelFinalReply)
	}
	return l.appendFileChangeStatusLine(l.requestFinalReply(ctx, session, l.DoneReason()), session)
}

// appendFileChangeStatusLine appends an engine-authored status line grounded
// strictly in TurnFileBackupLedger.ChangedFiles and the turn's tool/termination
// record (#365). It never inspects the model's reply text for claim words.
func (l *Loop) appendFileChangeStatusLine(reply string, session *Session) string {
	if strings.TrimSpace(reply) == "" {
		return reply
	}
	var changed []agenttools.TurnFileBackup
	if l.turnFileBackups != nil {
		changed = l.turnFileBackups.ChangedFiles()
	}
	if len(changed) > 0 {
		ws := ""
		if session != nil {
			ws = session.Workspace
		}
		paths := make([]string, 0, len(changed))
		for _, c := range changed {
			paths = append(paths, displayChangedFilePath(ws, c.OriginalPath))
		}
		return reply + "\n\nFiles changed: " + strings.Join(paths, ", ")
	}
	if l.needsNoFileChangeStatusLine(session) {
		return reply + "\n\nFiles changed: none"
	}
	return reply
}

func (l *Loop) needsNoFileChangeStatusLine(session *Session) bool {
	if strings.TrimSpace(l.DoneReason()) != "" {
		return true
	}
	if session == nil {
		return false
	}
	if slices.Contains(session.RequiredActionEvidence(), string(agenttools.OperationArtifactWrite)) {
		return true
	}
	return currentTurnAttemptedFileWriteWithoutResult(session)
}

func currentTurnAttemptedFileWriteWithoutResult(session *Session) bool {
	msgs := session.Messages()
	lastUser := -1
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			lastUser = i
			break
		}
	}
	succeeded := make(map[string]bool)
	for i := lastUser + 1; i < len(msgs); i++ {
		if msgs[i].Role == "tool" && msgs[i].ToolCallID != "" && !msgs[i].ToolFailed {
			succeeded[msgs[i].ToolCallID] = true
		}
	}
	for i := lastUser + 1; i < len(msgs); i++ {
		if msgs[i].Role != "assistant" {
			continue
		}
		for _, tc := range msgs[i].ToolCalls {
			if agenttools.WritesPersistentArtifact(tc.Function.Name) && !succeeded[tc.ID] {
				return true
			}
		}
	}
	return false
}

func displayChangedFilePath(workspace, originalPath string) string {
	if strings.TrimSpace(workspace) != "" {
		if rel, err := filepath.Rel(workspace, originalPath); err == nil && !strings.HasPrefix(rel, "..") {
			return "./" + filepath.ToSlash(rel)
		}
	}
	return originalPath
}

// recordTerminalSelection is RCA instrumentation (Rule 14): it records exactly
// what content a terminal loop path returned, from which selection source, and
// how that compares to the last committed assistant message (phase + snippet).
// This is the diagnostic that pins the geopolitical_sitrep class of defect —
// "the loop returned a stale fragment instead of the reflect synthesis" — by
// making the swap visible: if reflection_finalized committed a good answer but
// this event shows a different selected_head, the divergence is captured.
func (l *Loop) recordTerminalSelection(ctx context.Context, session *Session, selected, source string) {
	obs := llm.InferenceObserverFromContext(ctx)
	if obs == nil {
		return
	}
	assistantCount := 0
	for _, m := range session.Messages() {
		if m.Role == "assistant" {
			assistantCount++
		}
	}
	last := session.LastAssistantContent()
	obs.RecordEvent("loop_terminal_selection", "ok",
		"react loop selected terminal content",
		"The ReAct loop reached a terminal state and selected the content to return for the turn.",
		map[string]any{
			"source": source,
			// Why the loop stopped. terminate() records nothing itself, so without this field an
			// early end (repeat detector, churn, max turns) left no trace of its cause.
			"done_reason":          l.DoneReason(),
			"selected_len":         len(selected),
			"selected_head":        loopContentSnippet(selected, 200),
			"last_assistant_phase": session.LastAssistantPhase(),
			"last_assistant_head":  loopContentSnippet(last, 200),
			"assistant_msg_count":  assistantCount,
			"selection_diverged":   strings.TrimSpace(selected) != strings.TrimSpace(last),
		})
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
