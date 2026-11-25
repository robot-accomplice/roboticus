package core

import (
	"context"
	"sync/atomic"
)

// HumanWait marks the spans of a turn that are blocked on a PERSON, not on the framework.
//
// WHY THIS EXISTS. The stage watchdog cannot tell a stalled stage from a stage that is doing
// exactly what it should: waiting for an operator to approve a gated tool call. On loyd
// 2026-11-20 one approval wait produced eight error-level stage_liveness_warning events, eight
// turn-diagnostics writes and one user-facing "Haven't forgotten you" message, for a turn that
// was simply waiting for the operator to press approve. The operator was the slow part, and the
// framework reported itself as stalled.
//
// It is a MECHANISM, not a policy: it records that a human is the current blocker. What each
// reader does with that is its own decision. The watchdog reads it to stay quiet; nothing else
// reads it yet.
//
// A counter rather than a flag because waits can nest (a tool that itself asks a question inside
// an approved call), and a flag would be cleared by the inner wait finishing first.
type HumanWait struct {
	n atomic.Int64
}

type humanWaitKey struct{}

// WithHumanWait attaches a per-turn human-wait marker. Nil leaves ctx unchanged, so a caller with
// no marker to share installs nothing and every reader sees "no human is blocking".
func WithHumanWait(ctx context.Context, hw *HumanWait) context.Context {
	if hw == nil {
		return ctx
	}
	return context.WithValue(ctx, humanWaitKey{}, hw)
}

// Waiting reports whether a person is the current blocker. Nil-safe.
func (h *HumanWait) Waiting() bool {
	return h != nil && h.n.Load() > 0
}
