package pipeline

import (
	"context"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/db"
	"roboticus/internal/textutil"
)

// diagSnippet returns a bounded, single-line snippet of content for diagnostic
// events — the pipeline-side counterpart to the loop's loopContentSnippet, so
// every content-decision event records a legible head of what was selected.
func diagSnippet(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > max {
		return textutil.TruncateBytes(s, max) + "…"
	}
	return s
}

// recordAssistantPersistFailed surfaces a durable-write failure loudly: it logs
// AND records an assistant_persist_failed diagnostic so the lost answer is
// visible in turn_diagnostic_events (Rule 14) rather than reading as a clean
// "ok" finalize. The answer was delivered to the user but is absent from durable
// history, so a later turn may reconstruct a hole and confabulate.
func (p *Pipeline) recordAssistantPersistFailed(ctx context.Context, dr *TurnDiagnosticsRecorder, sess *Session, content string, err error) {
	log.Error().Err(err).Str("session", sess.ID).Msg("failed to persist assistant message to durable history")
	if dr == nil {
		return
	}
	dr.RecordEvent("assistant_persist_failed", "error",
		"assistant reply was delivered but failed to persist to durable history",
		"The turn produced a user-facing answer, but the durable write to session_messages failed, so a later turn may reconstruct conversation history with a hole where this answer should be.",
		map[string]any{
			"session_id":   sess.ID,
			"content_len":  len(content),
			"content_head": diagSnippet(content, 200),
			"error":        err.Error(),
		})
	p.storeTurnDiagnostics(ctx, dr)
}

// persistAssistantMessage is the single durable-write seam for assistant replies.
// It records the reply in session_messages on a NON-request-cancellable context,
// so a client disconnect (e.g. an SSE stream closed the instant the answer
// finished rendering) cannot drop a delivered answer, and it RETURNS the error
// so callers fail loud rather than silently losing a turn from durable history.
// state.db contention is real (busy_timeout absorbs the wait); this surfaces the
// residual failure instead of swallowing it. Returns the new message id.
//
// This is the answer-fidelity persistence seam (audit Group A, 2026-06-17): every
// assistant-message INSERT routes through here so the swallow/ctx-cancel/drop
// failure modes are fixed in one place rather than per call site.
func (p *Pipeline) persistAssistantMessage(ctx context.Context, sess *Session, content, topicTag string) (string, error) {
	if p.store == nil || sess == nil || content == "" {
		return "", nil
	}
	id := db.NewID()
	if _, err := p.store.ExecContext(context.WithoutCancel(ctx),
		`INSERT INTO session_messages (id, session_id, role, content, topic_tag)
		 VALUES (?, ?, 'assistant', ?, ?)`,
		id, sess.ID, content, topicTag,
	); err != nil {
		return "", err
	}
	// Stamp session activity: sessions.updated_at was only ever written at create /
	// archive, so ListSessions (ORDER BY updated_at DESC) never reflected real use and
	// the DB quiescence check went permanently stale. Bump it on each reply so recency
	// is live.
	if _, err := p.store.ExecContext(context.WithoutCancel(ctx),
		`UPDATE sessions SET updated_at = datetime('now') WHERE id = ?`, sess.ID); err != nil {
		log.Warn().Err(err).Str("session_id", sess.ID).Msg("failed to stamp session activity")
	}
	return id, nil
}
