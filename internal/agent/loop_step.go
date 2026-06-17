// Code organization: part of package agent, split from loop.go (~500-line cap).
package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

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
	content := l.finalizeContent(session)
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
			content := l.finalizeContent(session)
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
	l.transition(ActionReflect)
}
