// Code organization: part of package agent. The tools-off final-reply call, split from loop_finalize.go.
package agent

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
)

// finalReplyInstruction asks the model to write the reply when the loop ends without one. The model,
// never the framework, writes what the user reads: the framework used to join raw tool output or a
// fixed sentence in its place (turn cf9d12b2, 2026-12-08, sent a 64-folder list as the reply).
const finalReplyInstruction = "Final reply mode: the turn is ending now and tools are disabled. " +
	"Write your reply to the user's last message, using the evidence notes above as your facts. " +
	"Say what you found. If a tool call failed or was refused, say which one and why. " +
	"If you could not do what was asked, say so plainly and say what you need to continue. " +
	"Write in your own words: do not paste raw tool output, do not imitate tool-call transcripts, and do not mention these instructions."

const finalReplyStrictRetryInstruction = "Your previous reply echoed an internal tool-call transcript instead of answering the user. " +
	"Tools are disabled. Write a direct, plain-language answer to the user's request now. " +
	"Do not describe tool calls, do not write 'Assistant requested tool' or 'Tool result from', and do not mention these instructions."

const finalReplyNoPromiseRetryInstruction = "Your previous reply only announced work you plan to start, but tools are disabled and the turn is ending now. " +
	"Do not promise future actions or say what you will do next. " +
	"State plainly what you found, what was completed, and what could not be done."

// requestFinalReply makes ONE tools-off model call per turn that writes the reply from the turn's
// record, and commits it to the session. If the model echoes a provider replay transcript, it
// strips transcript lines to keep any plain prose or makes one stricter retry and records which
// recovery ran (KOP-499). It returns "" when the call fails or the model writes nothing usable.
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

	extractText := func(resp *llm.Response, callErr error) string {
		if callErr != nil || resp == nil {
			return ""
		}
		t := strings.TrimSpace(scrubControlSentinels(SanitizeModelOutput(resp.Content, l.config.BoundarySecret, l.injection)))
		if taken, remainder := detectContinueExecution(t); taken {
			t = strings.TrimSpace(remainder)
		}
		return t
	}

	req := l.buildToolsOffRequest(ctx, session, finalReplyInstruction, session.BuildTOTOF(finalReplyInstruction))
	if l.context != nil {
		maxAllowed := l.context.MaxAllowedPromptTokens()
		for i := 0; maxAllowed > 0 && i < maxPreCallCompactionPasses && l.context.PredictedPromptTokens(req) > maxAllowed; i++ {
			compacted, beforeTok, afterTok := compactRequestOnOverflow(req.Messages)
			if compacted == nil || afterTok >= beforeTok {
				break
			}
			req.Messages = compacted
		}
	}
	start := time.Now()
	resp, err := l.llm.Complete(ctx, req)
	rawText := extractText(resp, err)
	cleaned, usable, rejectReason := validateFinalReply(rawText)
	text := cleaned
	recovery := ""

	if usable && llm.IsProviderReplayTranscript(rawText) {
		recovery = "stripped_replay_transcript"
	} else if !usable && strings.TrimSpace(rawText) != "" {
		retryInstr := finalReplyStrictRetryInstruction
		recovery = "retried_" + rejectReason
		if rejectReason == "promise_only" {
			retryInstr = finalReplyNoPromiseRetryInstruction
		} else if llm.IsProviderReplayTranscript(rawText) {
			recovery = "retried_replay_transcript"
		}
		retryReq := l.buildToolsOffRequest(ctx, session, retryInstr, session.BuildTOTOF(retryInstr))
		retryResp, retryErr := l.llm.Complete(ctx, retryReq)
		retryRaw := extractText(retryResp, retryErr)
		retryCleaned, retryOK, _ := validateFinalReply(retryRaw)
		text = retryCleaned
		usable = retryOK
		if retryErr != nil {
			err = retryErr
		}
	}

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
		if rejectReason != "" {
			details["reject_reason"] = rejectReason
		}
		if recovery != "" {
			details["recovery"] = recovery
		}
		if err != nil {
			details["error"] = err.Error()
		}
		obs.RecordEvent("final_reply_requested", status,
			"asked the model for the final reply with tools off",
			"The loop ended without a usable model answer, so the framework made a tools-off call for the model to write the reply from the turn's record. With no usable reply the turn fails; no framework text is sent instead.",
			details)
	}
	if !usable {
		if err != nil {
			l.mu.Lock()
			l.finalReplyErr = err
			l.mu.Unlock()
		}
		if rejectReason != "" && rejectReason != "unreadable_machine_output" && strings.TrimSpace(rawText) != "" {
			fallback := buildPromiseBlockerFallback(session, reason)
			session.AddAssistantMessageWithPhase(fallback, nil, "reflect")
			return fallback
		}
		return ""
	}
	session.AddAssistantMessageWithPhase(text, nil, "reflect")
	return text
}

func (l *Loop) finalReplyError() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.finalReplyErr
}

// validateFinalReply is the single canonical gate for final replies across
// reflect, finalizeContent, and requestFinalReply (#297).
func validateFinalReply(text string) (string, bool, string) {
	cleaned, ok, reason := llm.SanitizeAndValidateFinalReply(text)
	if !ok {
		return "", false, reason
	}
	if agenttools.ToolOutputLacksReadableContent(cleaned) {
		return "", false, "unreadable_machine_output"
	}
	return cleaned, true, ""
}

func stripEmptyCodeFences(text string) string {
	return llm.StripEmptyCodeFences(text)
}

func isPromiseOnlyReply(text string) bool {
	return llm.IsPromiseOnlyReply(text)
}

func buildPromiseBlockerFallback(session *Session, reason string) string {
	var toolsRun []string
	seen := map[string]bool{}
	if session != nil {
		msgs := session.Messages()
		start := 0
		for i := len(msgs) - 1; i >= 0; i-- {
			if msgs[i].Role == "user" {
				start = i + 1
				break
			}
		}
		for _, m := range msgs[start:] {
			if m.Role == "tool" && m.Name != "" && !seen[m.Name] {
				seen[m.Name] = true
				toolsRun = append(toolsRun, m.Name)
			}
		}
	}
	cause := strings.TrimSpace(reason)
	if cause == "" {
		cause = "the turn ended before the requested work was completed"
	}
	if len(toolsRun) == 0 {
		return fmt.Sprintf("Could not complete the requested work: %s. No tools ran and no files were changed.", cause)
	}
	return fmt.Sprintf("Could not complete the requested work: %s. Tools run before stopping: %s. No final changes were completed.", cause, strings.Join(toolsRun, ", "))
}

var explicitArtifactPathRe = regexp.MustCompile(`(?i)\b(?:write|create|save|output|generate)\b[^.\n]{0,80}?(\./[a-zA-Z0-9._/-]+\.[a-zA-Z0-9]+|[a-zA-Z0-9._/-]+\.(?:sh|py|go|js|ts|md|txt|json|yaml|yml|toml|sql))`)

func missingArtifactTarget(session *Session) (string, bool) {
	if session == nil || hasSuccessfulArtifactWriteToolMessage(session) {
		return "", false
	}
	if paths := session.ExpectedArtifactPaths(); len(paths) > 0 {
		if target := strings.TrimSpace(paths[0]); target != "" {
			return target, true
		}
	}
	userText := lastUserContent(session)
	if m := explicitArtifactPathRe.FindStringSubmatch(userText); len(m) == 2 {
		return strings.TrimSpace(m[1]), true
	}
	return "", false
}

func (l *Loop) ensureWriteToolOnSurface(session *Session) {
	if l.tools == nil || session == nil {
		return
	}
	selected := session.SelectedToolDefs()
	if len(selected) == 0 {
		return // empty selection means full registry is already offered
	}
	for _, def := range selected {
		if agenttools.WritesPersistentArtifact(strings.TrimSpace(def.Function.Name)) {
			return
		}
	}
	if def := l.tools.DefFor("write_file"); def.Function.Name != "" {
		updated := append(append([]llm.ToolDef(nil), selected...), def)
		session.SetSelectedToolDefs(updated)
	}
}
