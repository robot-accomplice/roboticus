// Code organization: part of package agent, split from loop.go (~500-line cap).
package agent

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// finalizeOnDeadline terminates the loop on the wall-clock deadline and returns
// the terminal result. An empty finalization is reported as a failure rather
// than returned as an empty turn that the empty_response guard would silently
// retry to exhaustion. (Operator directive: if there is an empty response,
// report it as a failure.)
func (l *Loop) finalizeOnDeadline(ctx context.Context, session *Session, loopDuration time.Duration) (string, error) {
	l.terminate("wall-clock deadline exceeded")
	log.Warn().Str("session", session.ID).Dur("limit", loopDuration).Msg("ReAct loop hit wall-clock deadline")
	content := l.finalizeContent(ctx, session)
	l.recordTerminalSelection(ctx, session, content, "deadline.finalizeContent")
	if strings.TrimSpace(content) == "" {
		return "", core.NewError(core.ErrLLM, "empty response")
	}
	return content, nil
}

// stepThinking runs the StateThinking phase: instruction anti-fade injection,
// the deterministic pre-model finalization shortcut, then a model think. It
// returns terminal=true (with content/err) when the loop must return; otherwise
// it transitions state and returns terminal=false.
func (l *Loop) stepThinking(ctx context.Context, session *Session) (string, error, bool) {
	// Instruction anti-fade: inject compact reminder after 8+ turns
	// to prevent system prompt instruction drift (Rust parity).
	if l.turnCount >= 8 && l.turnCount%4 == 0 {
		l.injectInstructionReminder(session)
	}
	if content := l.synthesizeDeterministicPreModelFinalization(session); content != "" {
		session.AddAssistantMessageWithPhase(content, nil, "reflect")
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("deterministic_pre_model_finalization", "ok",
				"evidence-limited follow-up finalized without model inference",
				"The available inspection evidence fully bounded the follow-up answer, so the loop emitted the deterministic result before opening another model attempt.",
				map[string]any{"content_len": len(content)},
			)
		}
		l.transition(ActionFinish)
		return "", nil, false
	}

	action, err := l.think(ctx, session)
	if err != nil {
		// Hard max turn enforcement: return partial content + error.
		if errors.Is(err, ErrMaxTurns) {
			l.terminate("max turns exceeded")
			content := l.finalizeContent(ctx, session)
			l.recordTerminalSelection(ctx, session, content, "think_max_turns.finalizeContent")
			return content, err, true
		}
		l.terminate(fmt.Sprintf("thinking error: %v", err))
		return "", err, true
	}
	l.transition(action)
	return "", nil, false
}

// stepPersisting runs the StatePersisting phase: persist the turn, then take the
// deterministic post-tool finalization shortcut when the tool observation fully
// determines the answer; otherwise reflect.
func (l *Loop) stepPersisting(ctx context.Context, session *Session) {
	l.persist(ctx, session)
	if content := l.synthesizeDeterministicPostToolFinalization(session); content != "" {
		session.AddAssistantMessageWithPhase(content, nil, "reflect")
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("deterministic_post_tool_finalization", "ok",
				"proof-shaped post-tool contract finalized without reflection",
				"The current tool observation fully determined the requested answer, so the loop emitted the bounded result without paying another model reflection attempt.",
				map[string]any{"content_len": len(content)},
			)
		}
		l.transition(ActionFinish)
		return
	}
	// A-12 shaping: if this observe cycle ONLY hydrated tools via request_tools (no real
	// tool call yet), return to think with the newly hydrated tools live so the model
	// CALLS them. reflect disables tools (req.Tools=nil), so reflecting here could only
	// narrate the hydration ("Loaded: X. Call them directly now.") and finalize it —
	// which is the tool-stall defect. Bounded by MaxTurns + wall-clock deadline + detectLoop.
	if onlyRequestToolsHydratedThisCycle(session) {
		// Generation shaping (not a guard): carry a continuation instruction into the
		// next think turn so the model CALLS the tools it just loaded instead of
		// narrating the hydration back as an answer. This closes the residual parrot
		// path that deleting the reactive plumbing guard exposed — by shaping the model
		// toward the tool call, not by re-adding a string filter on the output.
		artifact := session.BuildContinuationArtifact(
			"You just loaded these tools via request_tools. Call them now to do the work; do not describe the hydration.",
			continuationInstruction)
		session.SetContinuationArtifact(&artifact)
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("hydration_forces_continuation", "info",
				"forced a think iteration after a bare tool-hydration step",
				"The most recent observation was a request_tools hydration with no other tool call, so the framework returned to think (tools live) with a continuation instruction so the model calls the tools it just loaded instead of narrating the hydration.",
				map[string]any{"source": "post_hydration_forced_continuation"})
		}
		l.transition(ActionThink)
		return
	}
	// SHAPING (not a guard), generalizing the request_tools hydration precedent above: after a REAL
	// tool observation, return to THINK with tools LIVE so the model can CHAIN the next tool call
	// (navigate -> read -> fill -> submit) rather than reflect (which disables tools) and be forced
	// into promissory narration that a brittle phrase-matcher then had to catch to continue. Reflect
	// is now the FINALIZER, entered from think only when the model stops calling tools (loop_think.go),
	// so its grounded synthesis + open-issue checks still fire exactly once, on the finalization turn.
	// Bounded by MaxTurns + wall-clock deadline + detectLoop.
	// Web-read grounding is now SHAPED here, not policed by a post-hoc guard (the literal-marker
	// grounding check was culled after it destroyed correct concise answers). When the latest real
	// observation is a web read, bind the answer to the fetched content and to honest "the page
	// didn't say" replies, so the model stays grounded without an output-matching guard.
	remainder := "You now have new tool results above. If more tool calls are needed to complete the task, make them now; otherwise write the final answer grounded in what the tools actually returned."
	if lastToolObservationIsWebRead(session) {
		remainder = "You now have web content above from the page(s) you fetched. Base your answer only on that retrieved content; cite the specific text you actually read, not prior knowledge. If the fetched page did not contain the answer, say so plainly rather than filling the gap from memory. If you still need to open or fetch another source, do that now; otherwise write the final answer grounded strictly in the retrieved page content."
	}
	artifact := session.BuildContinuationArtifact(remainder, continuationInstruction)
	session.SetContinuationArtifact(&artifact)
	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		obs.RecordEvent("post_tool_continuation", "info",
			"returned to think (tools live) after a tool observation",
			"After a real tool result the framework returned to the think phase with tools live so the model can chain the next tool call, rather than reflecting (tools disabled) after every single tool.",
			map[string]any{"source": "post_tool_think_continuation"})
	}
	l.transition(ActionThink)
}

// onlyRequestToolsHydratedThisCycle reports whether the most recent contiguous run of
// tool-result messages were ALL request_tools hydrations — i.e. this observe cycle only
// loaded tools onto the surface and has not called a real tool yet. When true the loop
// returns to think (with the hydrated tools live) so the model actually calls them,
// rather than reflect (which disables tools) and finalize the bare hydration. Bounded by
// MaxTurns + the wall-clock deadline + detectLoop, so a model that only ever hydrates
// still terminates.
// requestToolsName is the tool name emitted by tools.RequestToolsTool.Name(); the
// hydration predicate keys off it in tool-result messages.
const requestToolsName = "request_tools"

// lastToolObservationIsWebRead reports whether the most recent tool observation in the session
// was a web-read class tool (browser_navigate/read_page, http_fetch, etc.). Used to select the
// web-read grounding continuation instruction — shaping the model toward the fetched content
// rather than policing its output after the fact.
func lastToolObservationIsWebRead(session *Session) bool {
	msgs := session.Messages()
	for _, msg := range slices.Backward(msgs) {
		if msg.Role != "tool" {
			continue
		}
		if agenttools.OperationClassForName(msg.Name) != agenttools.OperationWebRead {
			return false
		}
		// Only shape toward "the page content you fetched" when the read actually SUCCEEDED with
		// readable content — a failed or transport-only read has nothing to ground in, and telling
		// the model to "cite the specific text you read" there would nudge fabrication. Mirrors the
		// precision of the removed latestSuccessfulWebReadToolMessage filter.
		return !toolMessageFailed(msg) &&
			!agenttools.WebReadOutputHasOnlyTransportStatus(msg.Content) &&
			strings.TrimSpace(msg.Content) != ""
	}
	return false
}

func onlyRequestToolsHydratedThisCycle(session *Session) bool {
	msgs := session.Messages()
	sawHydration := false
	for _, msg := range slices.Backward(msgs) {
		if msg.Role != "tool" {
			break
		}
		if msg.Name != requestToolsName {
			return false
		}
		sawHydration = true
	}
	return sawHydration
}
