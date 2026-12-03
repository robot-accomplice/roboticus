// Code organization: part of package pipeline. Rebuilds the record of what the agent has ALREADY
// DONE in a session, so a session restored after a suspend, restart, or approval continues the
// workflow instead of restarting it.
package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"

	"github.com/rs/zerolog/log"

	agenttools "kopos/internal/agent/tools"
	"kopos/internal/core"
	"kopos/internal/db"
	"kopos/internal/pipeline/turntext"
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
var ledgerSafeArgKeys = []string{"url", "uri", "path", "file_path", "ref", "selector", "name", "id", "query", "q", "pattern"}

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
	sess.SetPriorFindings(ledgerFindings(rows))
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
		fmt.Fprintf(&b, "(%d earlier actions omitted.)\n", omitted)
	}
	for i, r := range shown {
		fmt.Fprintf(&b, "%d. %s\n", i+1, ledgerLine(r))
	}
	return strings.TrimRight(b.String(), "\n")
}

// ledgerTarget renders WHAT an action was aimed at, in parentheses, or "" when nothing safe and
// identifying can be derived. A web read reuses the same fingerprint the failed-source memory
// already shows the model; everything else is limited to the allowlisted argument keys.
func ledgerTarget(toolName, rawInput string) string {
	if fp, ok := agenttools.WebSourceFingerprint(toolName, rawInput); ok {
		// Sanitize the fingerprint too. This branch is taken by every web-read tool, which makes it
		// the MOST likely credential carrier of the two paths, not the least -- a presigned URL or a
		// user:pass@host reaches the ledger here without ever touching the allowlist below.
		return "(" + truncateChars(sanitizeLedgerValue("url", fp), maxLedgerTargetChars) + ")"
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
		parts = append(parts, key+"="+sanitizeLedgerValue(key, s))
	}
	if len(parts) == 0 {
		return ""
	}
	sort.Strings(parts) // stable rendering: map iteration order must not vary the prompt
	return "(" + truncateChars(strings.Join(parts, " "), maxLedgerTargetChars) + ")"
}

// sanitizeLedgerValue strips credential material that lives INSIDE an allowlisted value.
//
// The allowlist answers "which argument NAMES may be shown"; it says nothing about what a permitted
// value can carry. A URL is the clearest case: `https://user:pass@host/x` and a presigned
// `?X-Amz-Signature=...` are both credentials sitting in a field the allowlist admits by design, and
// neither matches the keyword-shaped patterns the general redactor looks for. So the allowlist alone
// does not deliver the "no secret is silently leaked" property it was written to guarantee.
//
// Userinfo is dropped and the query string is reduced to its keys: a query's PRESENCE distinguishes
// two otherwise identical requests, which is all the ledger needs to say an action already happened,
// while its VALUES are where tokens and signatures live.
func sanitizeLedgerValue(key, value string) string {
	if key != "url" && key != "uri" {
		return value
	}
	u, err := url.Parse(value)
	if err != nil || u.Scheme == "" {
		return value // not a URL after all; the general redactor still applied upstream
	}
	u.User = nil // drop user:pass@
	if q := u.RawQuery; q != "" {
		var keys []string
		for k := range u.Query() {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		u.RawQuery = ""
		return u.String() + "?<" + strings.Join(keys, ",") + ">"
	}
	return u.String()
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

// ledgerObservedTools are the read-only enumerations whose findings the ledger states. Their output
// is names (paths, directory entries, a count), which is what a later turn needs once the turn that
// observed them has left the history window. Every other tool's output can carry file bodies,
// message contents or credentials and stays out of the ledger, as the argument allowlist does.
var ledgerObservedTools = map[string]bool{"glob_files": true, "list_directory": true}

// maxLedgerObservedChars bounds one action's findings: the ledger is in every prompt of the session.
// Names are admitted whole while they fit, and the rest are counted.
const maxLedgerObservedChars = 200

// ledgerObserved renders what a successful enumeration found, as ": <findings>", or "".
//
// RECORDED (suite at c914f0db, long_mixed_topic_continuity): the final question asked which docs
// facts had interrupted the session about 18 turns earlier. That turn had left the history window
// and the ledger said only "glob_files(path=.../docs) -> done", so the two roadmap files the search
// found were nowhere in the prompt. In 10 recorded final requests the names were in context once,
// and that is the only answer that named them.
func ledgerObserved(toolName, status, output string, truncated bool) string {
	if !ledgerObservedTools[toolName] || ledgerOutcome(status) != "done" {
		return ""
	}
	var names []string
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasSuffix(line, ":") { // a header such as "architecture docs under X:"
			continue
		}
		if strings.HasPrefix(line, "count=") || line == "no files matched" {
			return ": " + line
		}
		if strings.HasPrefix(line, "matched at least ") { // the tool's own note that it cut the list
			truncated = true
			continue
		}
		if i := strings.LastIndex(line, " ("); i > 0 && strings.HasSuffix(line, " bytes)") {
			line = line[:i] // a directory entry's size is not a finding
		}
		dir := strings.HasSuffix(line, "/")
		name := strings.TrimSuffix(line, "/")
		if i := strings.LastIndex(name, "/"); i >= 0 {
			name = name[i+1:]
		}
		if dir {
			name += "/"
		}
		names = append(names, name)
	}
	if len(names) == 0 {
		return ""
	}
	var b strings.Builder
	shown := 0
	for _, name := range names {
		if shown > 0 && b.Len()+len(", ")+len(name) > maxLedgerObservedChars {
			break
		}
		if shown > 0 {
			b.WriteString(", ")
		}
		b.WriteString(truncateChars(name, maxLedgerObservedChars))
		shown++
	}
	if rest := len(names) - shown; rest > 0 {
		fmt.Fprintf(&b, " (+%d more)", rest)
	}
	if truncated {
		return fmt.Sprintf(": found at least %d: %s", len(names), b.String())
	}
	return fmt.Sprintf(": found %d: %s", len(names), b.String())
}

// ledgerLine renders one action as the ledger shows it: tool, safe target, outcome, findings.
func ledgerLine(r db.ToolWorkRow) string {
	return r.ToolName + ledgerTarget(r.ToolName, r.Input) + " -> " + ledgerOutcome(r.Status) +
		ledgerObserved(r.ToolName, r.Status, r.Output, r.OutputTruncated)
}

// ledgerFindings returns the ledger lines of the actions that found something, in execution order.
func ledgerFindings(rows []db.ToolWorkRow) []string {
	var out []string
	for _, r := range rows {
		if ledgerObserved(r.ToolName, r.Status, r.Output, r.OutputTruncated) != "" {
			out = append(out, ledgerLine(r))
		}
	}
	return out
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
