// Code organization: part of package agent. The tools-off final-reply call, split from loop_finalize.go.
package agent

import (
	"context"
	"strings"
	"time"

	agenttools "kopos/internal/agent/tools"
	"kopos/internal/llm"
)

// finalReplyInstruction asks the model to write the reply when the loop ends without one. The model,
// never the framework, writes what the user reads: the framework used to join raw tool output or a
// fixed sentence in its place (turn cf9d12b2, 2026-12-08, sent a 64-folder list as the reply).
const finalReplyInstruction = "Final reply mode: the turn is ending now and tools are disabled. " +
	"Write your reply to the user's last message, using the tool results in the conversation above as your facts. " +
	"Say what you found. If a tool call failed or was refused, say which one and why. " +
	"If you could not do what was asked, say so plainly and say what you need to continue. " +
	"Write in your own words: do not paste raw tool output, and do not mention these instructions."

// requestFinalReply makes ONE tools-off model call per turn that writes the reply from the turn's
// record, and commits it to the session. It returns "" when the call fails or the model writes nothing
// usable: the turn then fails and the failure is reported, because no framework text may stand in.
//
// Every call is recorded (final_reply_requested) so its rate can be measured: it is an extra model
// call, and a rising rate means the loop is ending turns before the model has answered.
func (l *Loop) requestFinalReply(ctx context.Context, session *Session, reason string) string {
	l.mu.Lock()
	if l.finalReplyRequested {
		l.mu.Unlock()
		return ""
	}
	l.finalReplyRequested = true
	l.mu.Unlock()

	req := l.buildToolsOffRequest(ctx, session, finalReplyInstruction, session.BuildTOTOF(finalReplyInstruction))
	start := time.Now()
	resp, err := l.llm.Complete(ctx, req)
	text := ""
	if err == nil && resp != nil {
		text = strings.TrimSpace(scrubControlSentinels(SanitizeModelOutput(resp.Content, l.config.BoundarySecret, l.injection)))
		if taken, remainder := detectContinueExecution(text); taken {
			text = strings.TrimSpace(remainder)
		}
	}
	usable := answerIsReadable(text)

	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		status := "ok"
		if !usable {
			status = "error"
		}
		details := map[string]any{
			"reason":       reason,
			"tool_results": toolResultCount(session),
			"usable":       usable,
			"content_len":  len(text),
			"content_head": loopContentSnippet(text, 200),
			"duration_ms":  time.Since(start).Milliseconds(),
		}
		if err != nil {
			details["error"] = err.Error()
		}
		obs.RecordEvent("final_reply_requested", status,
			"asked the model for the final reply with tools off",
			"The loop ended without a usable model answer, so the framework made one tools-off call for the model to write the reply from the turn's record. With no usable reply the turn fails; no framework text is sent instead.",
			details)
	}
	if !usable {
		return ""
	}
	session.AddAssistantMessageWithPhase(text, nil, "reflect")
	return text
}

// answerIsReadable reports whether text can be delivered as an answer: not empty, not raw machine
// output (browser snapshots, transport status), and not this engine's own tool-history replay format
// parroted back (turn 054fe3b7). Deterministic and free.
func answerIsReadable(text string) bool {
	return strings.TrimSpace(text) != "" &&
		!agenttools.ToolOutputLacksReadableContent(text) &&
		!llm.IsProviderReplayTranscript(text)
}
