// Code organization: part of package agent, split from loop.go (~500-line cap). The ReAct
// turn-ceiling: a run that exhausts its turn budget stops at once and finalizes the work it has
// already banked.
package agent

import (
	"context"
	"fmt"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// UserInformer delivers a proactive in-flight message to whoever is driving the turn. It is the
// loop's only channel back to the user mid-run; nil means the run is unattended (an API session, a
// cron trigger, a benchmark), in which case there is nobody to tell.
type UserInformer interface {
	Inform(ctx context.Context, message string)
}

// turnCeilingReached reports whether the run must STOP at the turn ceiling. It is the single
// enforcement point shared by think() and reflect() -- the check used to be duplicated in both,
// which is how it drifted into two independent literals.
//
// Reaching the ceiling ENDS the run. The work banked so far is finalized rather than discarded,
// and the operator is told what stopped.
//
// WHY THERE IS NO LONGER AN ASK. The ceiling used to open a continuation approval and block the
// turn goroutine on ApprovalManager.Wait until the operator answered or approvals.timeout_seconds
// ran out. That timeout IS the whole turn budget (900s on loyd), so the "rescue" could cost more
// wall clock than the work it was rescuing, and the run died at the ceiling anyway when nobody
// answered. Measured on loyd 2026-11-21: the tool-approval gate, built on the same wait, turned a
// 95.3s model answer into a 900s provider_timeout, 89% of it dead wait. The affordance was given
// up deliberately: no measured turn ever used it successfully.
func (l *Loop) turnCeilingReached(ctx context.Context, session *Session, turn, maxTurns int, phase string) bool {
	if turn <= maxTurns {
		return false
	}
	log.Warn().Str("session", session.ID).Int("turn", turn).Int("max_turns", maxTurns).
		Str("phase", phase).Msg("ReAct loop hit max turn limit")

	l.recordCeilingEvent(ctx, "turn_ceiling_enforced", "warning",
		"run stopped at the ReAct turn ceiling",
		"The run exhausted its turn budget, so the work completed so far was finalized rather than discarded.",
		map[string]any{"turn": turn, "max_turns": maxTurns, "phase": phase})

	if l.informer != nil {
		l.informer.Inform(ctx, fmt.Sprintf(
			"I have used all %d turns on this task and it is not finished. I will answer with what I have so far.",
			maxTurns))
	}
	return true
}

// errMaxTurnsAt builds the terminal error for an enforced ceiling.
func errMaxTurnsAt(maxTurns int) error {
	return core.NewError(ErrMaxTurns, fmt.Sprintf("exceeded max turns (%d)", maxTurns))
}

// effectiveMaxTurns is the ceiling in force. Callers must hold l.mu.
func (l *Loop) effectiveMaxTurnsLocked() int {
	return l.config.MaxTurns
}

func (l *Loop) recordCeilingEvent(ctx context.Context, event, status, summary, narrative string, details map[string]any) {
	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		obs.RecordEvent(event, status, summary, narrative, details)
	}
}
