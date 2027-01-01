// Code organization: part of package agent, split by responsibility (~500-line cap).

package agent

import (
	"context"

	"roboticus/internal/llm"
)

// recordDraftRejectedAsAnswer is the RCA trail for a draft the finalizer did not ship (Rule 13).
// Without it the only observable effect is content the operator never saw, which is exactly what
// made turn 054fe3b7 take a full session to diagnose. The rejected bytes are recorded, because a
// summary of a fabrication is not evidence of it.
//
// It outlived the per-turn answer judges on purpose. They were deleted for costing a model round
// trip per turn with no measured quality return; the telemetry costs nothing and is the only
// record of a terminal path withholding or replacing the model's text. It therefore records
// dispositions the terminal-exit judge produces AND dispositions no judge was involved in, which
// is why judge_wired is a field rather than an assumption.
//
// disposition records what was DONE, which is the part an RCA needs and cannot infer. The event's
// PROSE is derived from it (draft_rejection_disposition.go) so the sentence a reader sees and the
// field beside it cannot describe two different outcomes.
func (l *Loop) recordDraftRejectedAsAnswer(ctx context.Context, session *Session, turn int, draft string, disposition draftDisposition) {
	obs := llm.InferenceObserverFromContext(ctx)
	if obs == nil {
		return
	}
	l.mu.Lock()
	noOps := l.noOpCount
	l.mu.Unlock()
	narrative := narrativeFor(disposition)
	obs.RecordEvent("draft_rejected_as_answer", "warning",
		narrative.summary,
		narrative.detail,
		map[string]any{
			"turn":           turn,
			"disposition":    string(disposition),
			"draft_len":      len(draft),
			"draft":          loopContentSnippet(draft, 500),
			"tool_results":   toolResultCount(session),
			"no_op_count":    noOps,
			"idle_threshold": l.config.IdleThreshold,
		})
}
