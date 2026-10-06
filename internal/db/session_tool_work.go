package db

import "context"

// ToolWorkRow is one durable record of an action the agent already took in a session: which tool
// ran, against what, and whether it succeeded. It is deliberately NOT the tool's output -- the
// output is unbounded (a browser snapshot is tens of KB) and is the most likely place for
// credentials and page content to sit, neither of which belongs in a rebuilt prompt.
type ToolWorkRow struct {
	ToolName string
	Input    string
	Status   string
	// Output is the head of the recorded tool output (at most toolWorkOutputHead bytes). The ledger
	// reads it only for read-only enumerations; see pipeline ledgerObserved.
	Output string
	// OutputTruncated reports that Output is only the head, so a count taken from it is a minimum.
	OutputTruncated bool
}

// toolWorkOutputHead bounds how much of each recorded output is loaded. An output can be 256 KB; the
// ledger renders at most a short list of names from it.
const toolWorkOutputHead = 4096

// LoadRecentToolWork returns the most recent tool calls of a session, oldest-first, so a rebuilt
// session can tell the model WHAT IT HAS ALREADY DONE.
//
// This closes a real continuity hole: session_messages only ever holds user/assistant/system rows,
// so a session rebuilt from it has no record of any action the agent took. A turn resumed after a
// suspend, a restart, or an approval therefore re-derived its plan from prose alone and REDID work
// that had already been performed -- for a web workflow that means re-navigating, re-filling, and in
// the worst case re-submitting. tool_calls is the durable record that was there all along; nothing
// read it back into the session.
func (s *Store) LoadRecentToolWork(ctx context.Context, sessionID string, limit int) ([]ToolWorkRow, error) {
	if sessionID == "" || limit <= 0 {
		return nil, nil
	}
	rows, err := s.QueryContext(ctx,
		`SELECT tool_name, input, COALESCE(status, ''), COALESCE(substr(output, 1, ?), ''), COALESCE(length(output), 0) > ?
		   FROM (
		     SELECT tc.tool_name, tc.input, tc.status, tc.output, tc.created_at, tc.rowid
		       FROM tool_calls tc
		       JOIN turns t ON t.id = tc.turn_id
		      WHERE t.session_id = ?
		      ORDER BY datetime(tc.created_at) DESC, tc.rowid DESC
		      LIMIT ?
		   )
		  ORDER BY datetime(created_at) ASC, rowid ASC`,
		toolWorkOutputHead, toolWorkOutputHead, sessionID, limit,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []ToolWorkRow
	for rows.Next() {
		var r ToolWorkRow
		if err := rows.Scan(&r.ToolName, &r.Input, &r.Status, &r.Output, &r.OutputTruncated); err != nil {
			continue
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
