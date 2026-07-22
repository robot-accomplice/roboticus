package db

import (
	"context"
	"fmt"
	"strings"
)

// TurnEfficiency is the recorded-state answer to "where did this run's tool budget actually go?"
//
// It exists because the v1.6.0 functional gate was attributed to "the workflow ran out of turns",
// and that attribution was never checked. Pulled from tool_calls, the same runs showed that a large
// share of every web session was spent re-observing state the agent had just changed, and that most
// large tool output was content the session had ALREADY received byte-identical. "Ran out of turns"
// was where the run stopped, not why.
//
// Every field is a count over recorded rows, so a claim about efficiency can be reproduced by hand
// from the same database rather than argued from a summary.
type TurnEfficiency struct {
	SessionID string
	Calls     int
	// Actions change state; Reads observe it. The split matters because a run whose reads dominate
	// is paying to re-perceive rather than to progress.
	Actions int
	Reads   int
	// ActThenRead counts an observation issued IMMEDIATELY after the agent's own action. This is the
	// round trip the framework charges to learn the result of what it just did.
	ActThenRead int
	// RepeatedActions counts actions issued more than once with identical arguments. No-argument
	// reads are EXCLUDED: two reads of `{}` are two different page states, not a repeat, and
	// counting them inflates the churn figure enormously (this exact mistake produced a 43% number
	// where the honest one was 15-22%).
	RepeatedActions int
	Failures        int
	// BytesServed is all tool output delivered; BytesRedundant is the part that was byte-identical
	// to output the session had already received.
	BytesServed    int64
	BytesRedundant int64
}

// RedundantPercent is the share of delivered tool output the session had already been given.
func (e TurnEfficiency) RedundantPercent() float64 {
	if e.BytesServed == 0 {
		return 0
	}
	return 100 * float64(e.BytesRedundant) / float64(e.BytesServed)
}

// ReadPercent is the share of calls spent observing rather than acting.
func (e TurnEfficiency) ReadPercent() float64 {
	if e.Calls == 0 {
		return 0
	}
	return 100 * float64(e.Reads) / float64(e.Calls)
}

// readToolPredicate matches the tools that OBSERVE rather than act. Kept as a SQL fragment in one
// place so every metric here classifies calls the same way; a split definition between the read
// count and the act-then-read count would make the two numbers silently incomparable.
//
// GLOB, not LIKE. In SQL LIKE, `_` is a single-character WILDCARD, so the original `LIKE '%_get%'`
// matched any name with "get" preceded by any one character: widget_create, budget_report,
// target_price and forget_me all classified as observations. GLOB treats `_` literally and `*` as
// the wildcard, which is what this predicate always meant. (GLOB is also case-SENSITIVE where LIKE
// is not; tool names in this codebase are lowercase by convention, and a case-insensitive match on
// "READ" would be a different bug.)
//
// The defect was latent rather than active -- no tool in the present registry trips it -- which is
// exactly why it survived: the numbers looked right. This file's own docstring exists to correct a
// false-precision error (counting no-argument reads as repeats, which turned an honest 15-22% into
// a false 43%), so a second false-precision bug of the same family in the measurement built to
// prevent them is worth naming rather than quietly patching.
const readToolPredicate = `(tc.tool_name GLOB '*read*' OR tc.tool_name GLOB '*_get*' OR tc.tool_name IN ('browser_tabs','browser_screenshot'))`

// LoadTurnEfficiency computes the efficiency picture for sessions with recorded tool activity since
// `since` (a SQLite datetime string; empty means all time), busiest first.
func (s *Store) LoadTurnEfficiency(ctx context.Context, since string, limit int) ([]TurnEfficiency, error) {
	if limit <= 0 {
		limit = 20
	}
	where := "1=1"
	args := []any{}
	if strings.TrimSpace(since) != "" {
		where = "tc.created_at >= ?"
		args = append(args, since)
	}

	rows, err := s.QueryContext(ctx, fmt.Sprintf(`
		SELECT t.session_id,
		       COUNT(*),
		       SUM(CASE WHEN %[1]s THEN 0 ELSE 1 END),
		       SUM(CASE WHEN %[1]s THEN 1 ELSE 0 END),
		       SUM(CASE WHEN COALESCE(tc.status,'') NOT IN ('success','ok','') THEN 1 ELSE 0 END),
		       SUM(LENGTH(COALESCE(tc.output,'')))
		  FROM tool_calls tc JOIN turns t ON t.id = tc.turn_id
		 WHERE %[2]s
		 GROUP BY t.session_id
		 ORDER BY COUNT(*) DESC
		 LIMIT %[3]d`, readToolPredicate, where, limit), args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []TurnEfficiency
	for rows.Next() {
		var e TurnEfficiency
		if err := rows.Scan(&e.SessionID, &e.Calls, &e.Actions, &e.Reads, &e.Failures, &e.BytesServed); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// The per-session detail metrics need their own passes; do them after the cursor closes so a
	// long read is not held open across further queries on a contended database.
	for i := range out {
		if err := s.fillEfficiencyDetail(ctx, &out[i], since); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// fillEfficiencyDetail adds the metrics that need per-session ordering or grouping.
func (s *Store) fillEfficiencyDetail(ctx context.Context, e *TurnEfficiency, since string) error {
	sinceClause, args := "", []any{e.SessionID}
	if strings.TrimSpace(since) != "" {
		sinceClause = " AND tc.created_at >= ?"
		args = append(args, since)
	}

	// Act -> read: an observation issued immediately after the agent's own action.
	if err := s.QueryRowContext(ctx, fmt.Sprintf(`
		WITH seq AS (
		  SELECT tc.tool_name tn, ROW_NUMBER() OVER (ORDER BY tc.created_at, tc.rowid) rn,
		         CASE WHEN %[1]s THEN 1 ELSE 0 END is_read
		    FROM tool_calls tc JOIN turns t ON t.id = tc.turn_id
		   WHERE t.session_id = ?%[2]s)
		SELECT COUNT(*) FROM seq a JOIN seq b ON b.rn = a.rn + 1
		 WHERE a.is_read = 0 AND b.is_read = 1`, readToolPredicate, sinceClause),
		args...).Scan(&e.ActThenRead); err != nil {
		return err
	}

	// Repeated actions, excluding no-argument reads: two reads of `{}` are two different page
	// states, not a repeat. Counting them is what turned an honest 15-22% into a false 43%.
	if err := s.QueryRowContext(ctx, fmt.Sprintf(`
		WITH d AS (
		  SELECT tc.tool_name, tc.input, COUNT(*) n
		    FROM tool_calls tc JOIN turns t ON t.id = tc.turn_id
		   WHERE t.session_id = ?%[1]s
		     AND NOT (COALESCE(tc.input,'') IN ('{}','') AND %[2]s)
		   GROUP BY tc.tool_name, tc.input)
		SELECT COALESCE(SUM(CASE WHEN n > 1 THEN n - 1 ELSE 0 END), 0) FROM d`, sinceClause, readToolPredicate),
		args...).Scan(&e.RepeatedActions); err != nil {
		return err
	}

	// Redundant bytes: output byte-identical to output already delivered this session.
	return s.QueryRowContext(ctx, fmt.Sprintf(`
		WITH d AS (
		  SELECT tc.output o, COUNT(*) n, LENGTH(tc.output) len
		    FROM tool_calls tc JOIN turns t ON t.id = tc.turn_id
		   WHERE t.session_id = ?%s AND LENGTH(COALESCE(tc.output,'')) > 0
		   GROUP BY tc.output)
		SELECT COALESCE(SUM((n - 1) * len), 0) FROM d`, sinceClause),
		args...).Scan(&e.BytesRedundant)
}
