// Code organization: part of package pipeline. The pipeline side of the tool-work ledger: it reads
// the durable record from the store and places the ledger and the findings note on the session.
// The rendering is in pipeline/workledger.
package pipeline

import (
	"context"
	"strings"

	"github.com/rs/zerolog/log"

	"kopos/internal/core"
	"kopos/internal/pipeline/turntext"
	"kopos/internal/pipeline/workledger"
)

// restoreToolWorkLedger reconstructs, from the durable tool_calls record, what the agent has already
// done in this session and hands it to the model as grounding.
//
// Without it a rebuilt session is prose-only: session_messages holds nothing but user, assistant,
// and system rows, so every action the agent took is invisible to the turn that resumes it. A long
// web workflow resumed that way re-navigates, re-fills, and can re-submit work it had already
// completed. The tool_calls table recorded all of it the whole time; nothing read it back.
func (p *Pipeline) restoreToolWorkLedger(ctx context.Context, sess *Session) {
	if p == nil || p.store == nil || sess == nil || strings.TrimSpace(sess.ID) == "" {
		return
	}
	limit := p.toolWorkLedgerLimit()
	if limit <= 0 {
		return // explicitly disabled by the operator
	}
	rows, err := p.store.LoadRecentToolWork(ctx, sess.ID, limit)
	if err != nil {
		// Fail LOUD in the log but not in the turn: a missing ledger degrades continuity, it does
		// not make the turn wrong, and refusing to run would be worse than running without it.
		log.Warn().Err(err).Str("session_id", sess.ID).Msg("failed to restore the prior tool-work ledger; the turn may redo completed work")
		return
	}
	if len(rows) == 0 {
		return
	}
	summary := workledger.Build(rows)
	if summary == "" {
		return
	}
	sess.SetPriorToolWorkSummary(summary)
	sess.SetPriorFindings(workledger.Findings(rows))
	log.Info().Str("session_id", sess.ID).Int("actions", len(rows)).
		Msg("restored the prior tool-work ledger so this turn continues rather than restarts")
}

// toolWorkLedgerLimit resolves the configured ledger size. 0 = auto; negative disables.
func (p *Pipeline) toolWorkLedgerLimit() int {
	if p.settings.ToolWorkLedgerEntries < 0 {
		return 0
	}
	if p.settings.ToolWorkLedgerEntries == 0 {
		return core.DefaultToolWorkLedgerEntries
	}
	return p.settings.ToolWorkLedgerEntries
}

// findingsNote renders the session's earlier findings as a trailing note for this turn, or "" when
// the turn does not refer back.
//
// WHY AFTER THE QUESTION, AND ONLY HERE (the session-names note's rule, sessionNamesNote). Replay
// of the recorded long_mixed_topic_continuity final request (suite at c914f0db): as recorded 0/6
// named a roadmap file; with the findings in the ledger, in front of the question, 0/6; with this
// note after the question 6/6. Context after the question also changes turns that need nothing
// from it, so the note is never placed on a turn that does not refer back, nor on a literal-only turn.
func findingsNote(findings []string, prompt string) string {
	if len(findings) == 0 || replyOnlyLiteral(prompt) != "" || !turntext.ReturnToPriorTopicPrompt(prompt) {
		return ""
	}
	return "[Observed earlier in this session, with tools]\n- " + strings.Join(findings, "\n- ")
}
