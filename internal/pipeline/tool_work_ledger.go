// Code organization: part of package pipeline. Rebuilds the record of what the agent has ALREADY
// DONE in a session, so a session restored after a suspend, restart, or approval continues the
// workflow instead of restarting it.
package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/rs/zerolog/log"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/db"
)

const (
	// maxLedgerLines caps how many actions the rendered ledger names individually. Beyond this the
	// summary reports the remainder as a count: the point is to stop the agent redoing work, and
	// forty-odd named actions already establishes that, while an unbounded list would crowd out the
	// turn's actual context.
	maxLedgerLines = 24
	// maxLedgerTargetChars bounds one action's target descriptor.
	maxLedgerTargetChars = 120
)

// ledgerSafeArgKeys are the argument names a ledger target may be built from. This is an ALLOWLIST,
// not a denylist, and that is deliberate: tool input is arbitrary operator- and model-authored JSON
// that routinely carries typed credentials (browser_type's text and identity_ref), file contents,
// and message bodies. Naming what may be shown means a new tool with a new secret-bearing argument
// is silently excluded rather than silently leaked.
var ledgerSafeArgKeys = []string{"url", "uri", "path", "file_path", "ref", "selector", "name", "id", "query", "q"}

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
	summary := buildToolWorkLedger(rows)
	if summary == "" {
		return
	}
	sess.SetPriorToolWorkSummary(summary)
	log.Info().Str("session_id", sess.ID).Int("actions", len(rows)).
		Msg("restored the prior tool-work ledger so this turn continues rather than restarts")
}

// toolWorkLedgerLimit resolves the configured ledger size. 0 = auto; negative disables.
func (p *Pipeline) toolWorkLedgerLimit() int {
	if p.toolWorkLedgerEntries < 0 {
		return 0
	}
	if p.toolWorkLedgerEntries == 0 {
		return core.DefaultToolWorkLedgerEntries
	}
	return p.toolWorkLedgerEntries
}

// buildToolWorkLedger renders the model-facing "already done" block. Actions keep their execution
// ORDER: for a multi-step workflow the sequence is the information ("navigated, then filled, then
// submitted"), and a set of tool names alone would not tell the agent where it got to.
func buildToolWorkLedger(rows []db.ToolWorkRow) string {
	if len(rows) == 0 {
		return ""
	}
	shown := rows
	omitted := 0
	if len(shown) > maxLedgerLines {
		// Keep the MOST RECENT actions: the tail is where the workflow actually got to, and the
		// head is the part most likely to already be reflected in the persisted prose.
		omitted = len(shown) - maxLedgerLines
		shown = shown[omitted:]
	}
	var b strings.Builder
	b.WriteString("You have ALREADY performed the following actions in this session. Do NOT repeat them. ")
	b.WriteString("Continue from where this leaves off; if an action below already achieved part of the task, treat that part as done.\n")
	if omitted > 0 {
		b.WriteString(fmt.Sprintf("(%d earlier actions omitted.)\n", omitted))
	}
	for i, r := range shown {
		b.WriteString(fmt.Sprintf("%d. %s%s -> %s\n", i+1, r.ToolName, ledgerTarget(r.ToolName, r.Input), ledgerOutcome(r.Status)))
	}
	return strings.TrimRight(b.String(), "\n")
}

// ledgerTarget renders WHAT an action was aimed at, in parentheses, or "" when nothing safe and
// identifying can be derived. A web read reuses the same fingerprint the failed-source memory
// already shows the model; everything else is limited to the allowlisted argument keys.
func ledgerTarget(toolName, rawInput string) string {
	if fp, ok := agenttools.WebSourceFingerprint(toolName, rawInput); ok {
		return "(" + truncateChars(fp, maxLedgerTargetChars) + ")"
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(rawInput), &args); err != nil || len(args) == 0 {
		return ""
	}
	var parts []string
	for _, key := range ledgerSafeArgKeys {
		v, ok := args[key]
		if !ok {
			continue
		}
		s, ok := v.(string)
		if !ok || strings.TrimSpace(s) == "" {
			continue
		}
		parts = append(parts, key+"="+s)
	}
	if len(parts) == 0 {
		return ""
	}
	sort.Strings(parts) // stable rendering: map iteration order must not vary the prompt
	return "(" + truncateChars(strings.Join(parts, " "), maxLedgerTargetChars) + ")"
}

// ledgerOutcome collapses a recorded status to what the model needs to decide whether to redo the
// action. A FAILED action is reported as failed rather than hidden: suppressing it would read as
// "already done" and stop the agent retrying something that never succeeded.
func ledgerOutcome(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "success", "ok", "":
		return "done"
	default:
		return "FAILED (" + status + ")"
	}
}
