// Code organization: part of package agent, split from loop.go (~500-line cap). The
// async-approval suspend/resume mechanism: a gated tool call in async mode yields the turn
// (freeing the goroutine, surviving a restart) instead of blocking, and a reconciler resumes
// it once the operator approves. The gate itself is yieldForApproval in loop_dispatch.go; the
// resume seeding is the daemon's reconciler.
package agent

import (
	"context"
	"errors"
	"fmt"

	"github.com/rs/zerolog/log"
)

// ResumeToolCallIDPrefix marks a tool_call synthesized by the yield-resume driver from an
// approval row (not model-emitted). The loop uses it to exempt an operator-approved resumed call
// from surface-membership pruning: its authorization is the approval, not the pruned tool
// surface, and the empty-content resume turn may have pruned the gated tool off the surface.
const ResumeToolCallIDPrefix = "resume-"

// suspendInfo captures why a turn yielded, for diagnostics and the terminal reason.
type suspendInfo struct {
	approvalID string
	toolName   string
	toolCallID string
}

// ErrTurnSuspended is returned by Run when the turn yielded at a gated tool call awaiting
// async approval. It is NOT a failure: the pipeline parks the turn (no reply) and a
// reconciler re-runs it once the operator approves. Callers distinguish it via errors.Is.
var ErrTurnSuspended = errors.New("agent: turn suspended awaiting approval")

// finalizeSuspend ends the run for an async-approval yield. It records the terminal reason
// for diagnostics and returns ErrTurnSuspended (not a failure): the pipeline parks the turn
// with no reply, and a reconciler resumes it once the operator approves. No content is
// synthesized — an answer would be premature while the workflow is mid-flight.
func (l *Loop) finalizeSuspend(_ context.Context, session *Session) (string, error) {
	l.mu.Lock()
	info := l.suspended
	reason := "suspended awaiting approval"
	if info != nil {
		reason = fmt.Sprintf("suspended awaiting approval of %s (%s)", info.toolName, info.approvalID)
	}
	l.doneReason = reason
	l.mu.Unlock()
	log.Info().Str("session", session.ID).Str("reason", reason).Msg("ReAct loop suspended (async approval yield)")
	return "", ErrTurnSuspended
}
