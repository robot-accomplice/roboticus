package tools

import (
	"context"
	"strings"

	"kopos/internal/textutil"
)

// Fetching a tool result the turn no longer has in front of it is memory recall, so it lives on
// recall_memory rather than in a retrieval tool of its own. The output is already durable in
// tool_calls (instrumentation requires that of it) and recall_memory is already the single place
// the agent goes for something it needs and cannot see.
//
// It exists because the context builder now stubs older tool results out of the request to keep a
// turn inside the model's window (see stubChunkToolResults). Without a way to fetch one back that
// bound would be lossy, and the only recovery left would be running the tool again, which for a
// side-effecting tool is not a recovery, it is a repeat.

// recalledToolOutputCap bounds a recalled payload. The reason the result left the context was its
// size, so handing back the whole thing would undo the bound that removed it. The cap is generous
// enough to answer "what did that call actually return" and small enough that a recall cannot
// re-inflate the request past the window.
const recalledToolOutputCap = 6000

// recallToolOutput returns the durable record of one tool call made earlier in this SESSION.
//
// The lookup is scoped to the caller's session, which is the access boundary: tool output can
// contain page contents, file contents and command results, and one session must not be able to
// read another's by guessing an id. Reports (nil, false) when it cannot answer, so Execute falls
// through to the ordinary recall paths instead of dead-ending.
func (t *MemoryRecallTool) recallToolOutput(ctx context.Context, toolCallID string, tctx *Context) (*Result, bool) {
	if t.store == nil || tctx == nil {
		return nil, false
	}
	sessionID := strings.TrimSpace(tctx.SessionID)
	toolCallID = strings.TrimSpace(toolCallID)
	if sessionID == "" || toolCallID == "" {
		return nil, false
	}

	// The ledger's primary key is turn_id + ":" + the model's own tool_call_id, so the id the model
	// can see is reconstructed here rather than matched loosely: an exact key comparison, not a
	// LIKE, and confined to turns belonging to this session.
	row := t.store.QueryRowContext(ctx,
		`SELECT tool_name, COALESCE(output, ''), status
		   FROM tool_calls
		  WHERE turn_id IN (SELECT id FROM turns WHERE session_id = ?)
		    AND id = turn_id || ':' || ?`, sessionID, toolCallID)

	var toolName, output, status string
	if err := row.Scan(&toolName, &output, &status); err != nil {
		return nil, false
	}

	if strings.TrimSpace(output) == "" {
		return &Result{
			Output: "Tool call '" + toolCallID + "' (" + toolName + ", " + status +
				") is on record for this session but stored no output. It ran; there is nothing further to retrieve.",
			Source: "builtin",
		}, true
	}

	body := textutil.TruncateBytes(output, recalledToolOutputCap)
	note := ""
	if len(body) < len(output) {
		note = "\n[truncated: this result was removed from context for its size in the first place]"
	}
	return &Result{
		Output: recalledOutputPrefix + toolName + " (tool_call_id " + toolCallID + ", " + status + "):\n" + body + note,
		Source: "builtin",
		// The stored output of a mail or web read is still that outside author's text: recalling it
		// by id must limit the turn as the first read did (KOP-311).
		OutsideAuthor: TaintsTurn(toolName) || StoredOutputMayBeOutside(toolName),
	}, true
}

// recalledOutputPrefix opens a recall-by-id result: the recalled tool's name, its id and status,
// then the stored output on the next line.
const recalledOutputPrefix = "Recalled output of "

// listSessionToolCallIDs returns up to 20 valid tool_call_ids recorded for the
// caller's session so an unknown tool_call_id miss can report the exact valid
// handles rather than falling back to an unrelated topic search (#263).
func (t *MemoryRecallTool) listSessionToolCallIDs(ctx context.Context, tctx *Context) []string {
	if t.store == nil || tctx == nil {
		return nil
	}
	sessionID := strings.TrimSpace(tctx.SessionID)
	if sessionID == "" {
		return nil
	}
	rows, err := t.store.QueryContext(ctx,
		`SELECT id, turn_id
		   FROM tool_calls
		  WHERE turn_id IN (SELECT id FROM turns WHERE session_id = ?)
		  ORDER BY rowid DESC
		  LIMIT 20`, sessionID)
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()

	seen := make(map[string]struct{}, 20)
	var ids []string
	for rows.Next() {
		var fullID, turnID string
		if err := rows.Scan(&fullID, &turnID); err != nil {
			continue
		}
		callID := strings.TrimPrefix(fullID, turnID+":")
		if callID == "" {
			continue
		}
		if _, dup := seen[callID]; dup {
			continue
		}
		seen[callID] = struct{}{}
		ids = append(ids, callID)
	}
	return ids
}
