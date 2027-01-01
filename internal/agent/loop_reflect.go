// Code organization: part of package agent, split from loop.go by responsibility to honor the ~500-line cap.
package agent

import (
	"context"
	"fmt"
	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/session"
	"roboticus/internal/textutil"
	"regexp"
	"strings"

	"github.com/rs/zerolog/log"
)

func (l *Loop) reflect(ctx context.Context, session *Session) (Action, error) {
	l.mu.Lock()
	prevState := l.state
	if prevState == StateReflecting {
		l.turnCount++
	}
	turn := l.turnCount
	maxTurns := l.effectiveMaxTurnsLocked()
	l.mu.Unlock()

	if l.turnCeilingReached(ctx, session, turn, maxTurns, "reflect") {
		return ActionFinish, errMaxTurnsAt(maxTurns)
	}

	totof := session.BuildTOTOF(reflectInstruction)
	req := l.buildReflectRequest(ctx, session, totof)
	logReflectRequest(turn, session, totof, req)

	resp, err := l.llm.Complete(ctx, req)
	if err != nil {
		return ActionFinish, core.WrapError(core.ErrLLM, "reflection failed", err)
	}

	resp.Content = SanitizeModelOutput(resp.Content, l.config.BoundarySecret, l.injection)
	route := routeForInferenceOutcome(req.Model, resp.Provider, resp.Model)
	logReflectResponse(turn, session, route, resp)

	trimmed := strings.TrimSpace(resp.Content)

	// After a path-ending denial this call writes the reply and nothing else (KOP-394): a request
	// for more execution or a tool call is not honoured, and its text, if any, is the answer.
	// With no text, finalizeContent states the refusal from the record: the model wrote nothing.
	if l.policyStoppedThisTurn() {
		finalized := strings.TrimSpace(scrubControlSentinels(resp.Content))
		if taken, remainder := detectContinueExecution(resp.Content); taken {
			finalized = strings.TrimSpace(remainder)
		}
		if cleaned, ok, rejectReason := validateFinalReply(finalized); ok {
			session.AddAssistantMessageWithPhase(cleaned, nil, "reflect")
			recordReflectFinalized(ctx, "policy_stop_model_reply", cleaned)
		} else if finalized != "" {
			recordReflectFinalized(ctx, "rejected:"+rejectReason, "")
		}
		return ActionFinish, nil
	}

	if taken, remainder := detectContinueExecution(resp.Content); taken {
		return l.continueReflectionExecution(ctx, session, remainder,
			"post-observation reflection requested more execution",
			"The framework finished one execution cycle, reflected on the observed results, and explicitly decided that more execution was still required.",
			map[string]any{
				"reason": remainder,
			}), nil
	}

	if len(resp.ToolCalls) > 0 {
		return l.continueReflectionWithToolCalls(ctx, session, trimmed, resp), nil
	}

	// An empty reflection commits nothing. finalizeContent then asks the model once more for the
	// reply (requestFinalReply); the framework no longer joins raw tool output in its place.
	if trimmed == "" {
		recordReflectFinalized(ctx, "empty", "")
		return ActionFinish, nil
	}

	finalized := scrubControlSentinels(resp.Content)
	cleaned, ok, rejectReason := validateFinalReply(finalized)
	if !ok {
		recordReflectFinalized(ctx, "rejected:"+rejectReason, "")
		return ActionFinish, nil
	}
	session.AddAssistantMessageWithPhase(cleaned, nil, "reflect")
	recordReflectFinalized(ctx, "model_synthesis", cleaned)
	return ActionFinish, nil
}

// recordReflectFinalized is RCA instrumentation (Rule 14): it records that a
// reflect phase committed a finalizable answer to the session, and a snippet of
// it, so a later terminal-selection event can be compared against what reflect
// actually produced. This is the diagnostic that distinguishes "the model's good
// synthesis was committed but the loop returned something else" from "the
// synthesis was never committed."
func recordReflectFinalized(ctx context.Context, path, content string) {
	obs := llm.InferenceObserverFromContext(ctx)
	if obs == nil {
		return
	}
	obs.RecordEvent("reflection_finalized", "ok",
		"reflection committed a finalizable answer",
		"The post-observation reflection phase produced a finalizable answer and committed it to the session as the turn's candidate final content.",
		map[string]any{
			"path":         path,
			"content_len":  len(content),
			"content_head": loopContentSnippet(content, 200),
		})
}

// loopContentSnippet returns a bounded, single-line snippet for diagnostics.
func loopContentSnippet(content string, maxLen int) string {
	s := strings.Join(strings.Fields(content), " ")
	if len(s) > maxLen {
		return textutil.TruncateBytes(s, maxLen) + "…"
	}
	return s
}

// continueReflectionExecution records a structured continuation artifact and
// the reflection_continues_execution event, then routes back to think.
//
// Line-aware sentinel detection (the detectContinueExecution caller) consumes
// the leading prose AND the sentinel as control text that MUST NOT be persisted
// via session.AddAssistantMessage*. Only the remainder (the model's stated
// reason for continuing) is forwarded — and that, too, lives only inside the
// continuation artifact, never the chat transcript.
func (l *Loop) continueReflectionExecution(ctx context.Context, sess *Session, reason, title, description string, details map[string]any) Action {
	artifact := sess.BuildContinuationArtifact(reason, continuationInstruction)
	sess.SetContinuationArtifact(&artifact)
	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		obs.RecordEvent("reflection_continues_execution", "warning", title, description, details)
	}
	return ActionThink
}

// continueReflectionWithToolCalls handles the reflection branch where the model
// returned tool calls, persisting the assistant message and routing to act.
func (l *Loop) continueReflectionWithToolCalls(ctx context.Context, sess *Session, remainder string, resp *llm.Response) Action {
	artifact := sess.BuildContinuationArtifact(remainder, continuationInstruction)
	sess.SetContinuationArtifact(&artifact)
	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		obs.RecordEvent("reflection_continues_execution", "warning",
			"post-observation reflection requested more execution",
			"The post-observation reflection phase returned tool calls instead of a final answer, so the framework treated the response as an explicit request to continue execution.",
			map[string]any{
				"tool_call_count": len(resp.ToolCalls),
				"source":          "tool_calls",
				"reason":          remainder,
			},
		)
	}
	// Defensive scrub: the line-aware detector already returned false here, so
	// the sentinel should not be present — but we scrub regardless so a future
	// model behavior change cannot leak the framework control token into chat
	// (R-AGENT-198).
	sess.AddAssistantMessageWithReasoning(scrubControlSentinels(resp.Content), resp.ReasoningContent, resp.ToolCalls, "reflect")
	return ActionAct
}

// buildReflectRequest constructs the reflect-phase request from full session
// history with the TOTOF brief as a trailing system overlay.
//
// Previously reflect built a synthetic 2-message scaffold from
// totof.Messages(), which replaced history entirely and severed
// conversation continuity for the duration of the reflect call.
//
// We clear req.Tools after construction because reflectInstruction
// declares "tools are disabled" — the request must not advertise
// tool definitions or the model can ignore that directive. This
// matches prior reflect behavior (no Tools on the synthetic reflect
// request) while preserving full conversation memory.
//
// Architecture-rule anchor: docs/architecture-rules-diagrams.md
// §6.7 "ReAct Reflection Memory Layering".
func (l *Loop) buildReflectRequest(ctx context.Context, sess *Session, totof session.TOTOF) *llm.Request {
	return l.buildToolsOffRequest(ctx, sess, reflectInstruction, totof)
}

// buildToolsOffRequest is the reflect request shape with its instruction as a parameter, shared by
// reflect and the final-reply call (loop_final_reply.go) so the two cannot drift apart.
func (l *Loop) buildToolsOffRequest(ctx context.Context, sess *Session, instruction string, totof session.TOTOF) *llm.Request {
	overlay := []string{instruction, totof.RenderOverlay()}
	if note := refusalNote(l.refusalsThisTurn()); note != "" {
		overlay = append(overlay, note)
	}
	req := l.context.BuildRequestWithTrailingSystemOverlay(sess, overlay)
	applyRequestControlsFromContext(ctx, req)
	if sess != nil && sess.SlowLocalRoute() && len(req.Tools) > 0 {
		// On a slow local route, stripping req.Tools, rewriting msg[0] (## Tool Use),
		// or collapsing prior tool messages invalidates 100% of the local KV cache
		// (25-48s cold prefill on this call and again on the next turn). Keep the
		// append-only prefix byte-identical and enforce tools-off via tool_choice="none"
		// plus the trailing overlay instruction.
		req.ToolChoice = llm.ToolChoiceNone
		return req
	}
	req.Tools = nil
	req.Messages = sanitizeToolsOffMessages(collapseToolsOffEvidence(req.Messages))
	return req
}

const (
	toolsOffEvidenceHeader = "EVIDENCE COLLECTED DURING THIS TURN (reference notes only; answer the user in plain prose and do not imitate this format):"
	toolsOffToolUseBlock   = "---\n## Tool Use\nTools are disabled for this final reply. Answer directly in plain language using only the observed results in this conversation.\n---\n"
)

var (
	toolUseSectionDelimitedRE = regexp.MustCompile(`(?s)---\n## Tool Use\n.*?---\n`)
	toolUseSectionPlainRE     = regexp.MustCompile(`(?s)## Tool Use\n.*?(?:\n---\n|\n## |\z)`)
	recallStubMarkerRE        = regexp.MustCompile(`(?i)call\s+recall_memory\s+with\s+tool_call_id`)
)

// sanitizeToolsOffMessages removes contradictory tool-calling instructions from
// system messages on a tools-off request (reflect / requestFinalReply) so the
// model is never simultaneously told "tools are disabled" and "you MUST call
// search_capabilities / emit JSON tool_call" (#299).
func sanitizeToolsOffMessages(msgs []llm.Message) []llm.Message {
	const (
		toolGroundingInjectedNote = "The answer to this turn depends on current or external state. Check that state with a tool before you answer. If no available tool can check it, say so instead of answering from memory."
		toolGroundingToolsOffNote = "The answer to this turn depends on current or external state. If the observed results do not show that state, say so instead of answering from memory."
	)
	out := make([]llm.Message, len(msgs))
	for i, m := range msgs {
		c := m.Content
		switch m.Role {
		case "system":
			if toolUseSectionDelimitedRE.MatchString(c) {
				c = toolUseSectionDelimitedRE.ReplaceAllString(c, toolsOffToolUseBlock)
			} else if toolUseSectionPlainRE.MatchString(c) {
				c = toolUseSectionPlainRE.ReplaceAllStringFunc(c, func(match string) string {
					if strings.HasSuffix(match, "\n## ") {
						return toolsOffToolUseBlock + "\n## "
					}
					return toolsOffToolUseBlock
				})
			}
			c = strings.ReplaceAll(c, toolGroundingInjectedNote, toolGroundingToolsOffNote)
			c = strings.ReplaceAll(c,
				"Check that state with a tool before you answer.",
				"If the observed results do not show that state, say so instead of answering from memory.",
			)
		case "user":
			// roboticus appends toolGroundingExecutionNote to the turn's user message.
			// Match only the exact framework-injected note so user words stay untouched.
			c = strings.ReplaceAll(c, toolGroundingInjectedNote, toolGroundingToolsOffNote)
		}
		m.Content = c
		out[i] = m
	}
	return out
}

// collapseToolsOffEvidence removes structured tool-call and tool-result messages from a
// tools-off request and folds their observations into a single system evidence block.
// Compacted stubs that tell the model to call recall_memory are omitted and replaced
// with a count of omitted results so the tools-off prompt never instructs a tool call (#299).
func collapseToolsOffEvidence(msgs []llm.Message) []llm.Message {
	var evidence []string
	omittedStubs := 0
	out := make([]llm.Message, 0, len(msgs))
	for _, m := range msgs {
		if m.Role == "tool" || m.ToolCallID != "" {
			name := strings.TrimSpace(m.Name)
			if name == "" {
				name = "tool"
			}
			body := strings.TrimSpace(m.Content)
			if body == "" {
				continue
			}
			if recallStubMarkerRE.MatchString(body) {
				omittedStubs++
				continue
			}
			evidence = append(evidence, "- ["+name+"] "+body)
			continue
		}
		if m.Role == "assistant" && len(m.ToolCalls) > 0 {
			continue
		}
		out = append(out, m)
	}
	if omittedStubs > 0 {
		evidence = append(evidence, fmt.Sprintf("- [omitted] %d earlier tool result(s) were compacted and are not shown.", omittedStubs))
	}
	if len(evidence) == 0 {
		return out
	}
	block := llm.Message{
		Role:        "system",
		Content:     toolsOffEvidenceHeader + "\n" + strings.Join(evidence, "\n"),
		ContextKind: llm.ContextKindExecutionOverlay,
	}
	// Place the evidence block right before any trailing reflection/instruction overlays so
	// the model reads the evidence and then the final-reply instruction last.
	insertAt := len(out)
	for insertAt > 0 && out[insertAt-1].Role == "system" &&
		(out[insertAt-1].ContextKind == llm.ContextKindReflection || out[insertAt-1].ContextKind == llm.ContextKindExecutionOverlay) {
		insertAt--
	}
	out = append(out, llm.Message{})
	copy(out[insertAt+1:], out[insertAt:])
	out[insertAt] = block
	return out
}

// logReflectRequest emits the send-side reflection instrumentation.
func logReflectRequest(turn int, sess *Session, totof session.TOTOF, req *llm.Request) {
	lastUserSnippet := lastRoleSnippet(req.Messages, "user", 200)
	log.Debug().
		Int("turn", turn).
		Str("session", sess.ID).
		Str("llm", routeForInferenceOutcome(req.Model, "", "")).
		Int("messages", len(req.Messages)).
		Int("totof_observations", len(totof.AuthoritativeObservedResult)).
		Int("totof_open_issues", len(totof.OpenIssues)).
		Str("model", req.Model).
		Str("last_user", lastUserSnippet).
		Msg("agent loop: sending reflection request")
}

// logReflectResponse emits the receive-side reflection instrumentation.
func logReflectResponse(turn int, sess *Session, route string, resp *llm.Response) {
	respSnippet := resp.Content
	if len(respSnippet) > 200 {
		respSnippet = textutil.TruncateBytes(respSnippet, 200) + "…"
	}
	log.Info().
		Int("turn", turn).
		Str("session", sess.ID).
		Str("llm", route).
		Str("provider", resp.Provider).
		Int("tool_calls", len(resp.ToolCalls)).
		Int("content_len", len(resp.Content)).
		Str("finish_reason", resp.FinishReason).
		Str("model", resp.Model).
		Str("content_preview", respSnippet).
		Msg("agent loop: reflection response received")
}
