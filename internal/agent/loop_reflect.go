// Code organization: part of package agent, split from loop.go by responsibility to honor the ~500-line cap.
package agent

import (
	"context"
	"fmt"
	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/session"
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
	maxTurns := l.config.MaxTurns
	l.mu.Unlock()

	if turn > maxTurns {
		log.Warn().Str("session", session.ID).Int("max_turns", maxTurns).Msg("ReAct loop hit max turn limit during reflection")
		return ActionFinish, core.NewError(ErrMaxTurns, fmt.Sprintf("exceeded max turns (%d)", maxTurns))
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

	if isPromissoryAssistantContent(trimmed) && toolResultCount(session) > 0 {
		return l.continueReflectionExecution(ctx, session, trimmed,
			"post-observation reflection returned promissory execution text",
			"The post-observation reflection phase described a future execution step instead of finalizing from evidence, so the framework treated it as continuation state.",
			map[string]any{
				"source": "promissory_reflection",
				"reason": trimmed,
			}), nil
	}

	if continueNeeded, reason := reflectionOpenIssueStillRequiresExecution(totof.OpenIssues, session); continueNeeded {
		return l.continueReflectionExecution(ctx, session, reason,
			"post-observation reflection still has unmet evidence requirements",
			"The reflection artifact contained a structured open issue whose required typed proof was still absent, so the framework continued execution without relying on a model control phrase.",
			map[string]any{
				"source": "structured_open_issue",
				"reason": reason,
			}), nil
	}

	if continueNeeded, reason, details := reflectionMissingRequiredActionEvidence(session, trimmed); continueNeeded {
		return l.continueReflectionExecution(ctx, session, reason,
			"post-observation reflection still lacks required action proof",
			"The pipeline required action-specific proof for this turn, but the reflection response tried to finalize before that proof existed.",
			details), nil
	}

	if trimmed == "" {
		if toolResultCount(session) > 0 {
			content := strings.TrimSpace(l.synthesizeFromToolResults(session))
			if content != "" {
				session.AddAssistantMessageWithPhase(content, nil, "reflect")
			}
		}
		recordReflectFinalized(ctx, "empty_synthesized_from_tools", session.LastAssistantContent())
		return ActionFinish, nil
	}

	finalized := scrubControlSentinels(resp.Content)
	session.AddAssistantMessageWithPhase(finalized, nil, "reflect")
	recordReflectFinalized(ctx, "model_synthesis", finalized)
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
func loopContentSnippet(content string, max int) string {
	s := strings.Join(strings.Fields(content), " ")
	if len(s) > max {
		return s[:max] + "…"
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
	overlay := []string{reflectInstruction, totof.RenderOverlay()}
	req := l.context.BuildRequestWithTrailingSystemOverlay(sess, overlay)
	applyRequestControlsFromContext(ctx, req)
	req.Tools = nil
	return req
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
		respSnippet = respSnippet[:200] + "…"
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
