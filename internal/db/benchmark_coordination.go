package db

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// IsBenchmarkScopeKey reports whether a session scope_key belongs to a benchmark exercise
// session ("benchmark" or "benchmark:<id>").
func IsBenchmarkScopeKey(scopeKey string) bool {
	s := strings.TrimSpace(scopeKey)
	return s == "benchmark" || strings.HasPrefix(s, "benchmark:")
}

// nonBenchmarkScopeSQL returns a SQL AND clause excluding benchmark sessions from background
// memory curation queries (episode summaries, fact extraction, image description, correction
// capture, and agency rule extraction). alias is a fixed table alias written in code.
func nonBenchmarkScopeSQL(alias string) string {
	return " AND (" + alias + ".scope_key IS NULL OR (" + alias + ".scope_key <> 'benchmark' AND " + alias + ".scope_key NOT LIKE 'benchmark:%'))"
}

// nonAutonomousSessionSQL returns a SQL AND clause excluding non-interactive and
// autonomous (agency/cron) sessions from user-memory consolidation jobs such as
// fact extraction, episode summarization, and correction capture.
func nonAutonomousSessionSQL(alias string) string {
	return " AND COALESCE(" + alias + ".non_interactive, 0) = 0" +
		" AND LOWER(COALESCE(" + alias + ".agent_id, '')) <> 'agency'" +
		" AND LOWER(COALESCE(" + alias + ".scope_key, '')) NOT LIKE 'agency:%'" +
		" AND LOWER(COALESCE(" + alias + ".scope_key, '')) NOT LIKE 'cron:%'"
}

// DefaultBenchmarkStaleAfter bounds how long a 'running' baseline_run is treated as
// genuinely in-flight. There is no heartbeat yet, so a crashed process can leave a
// 'running' row forever; a row older than this is assumed abandoned and ignored by
// the cross-process duplicate check. Generous enough for a normal per-model exercise.
const DefaultBenchmarkStaleAfter = 30 * time.Minute

// RunningBenchmark identifies an in-flight exercise run for a model. Because both
// the daemon (dashboard UI) and the `models exercise` CLI write baseline_runs, this
// is visible across processes — the basis for refusing a duplicate concurrent run of
// the same model (which would interleave scorecard writes).
type RunningBenchmark struct {
	Model     string `json:"model"`
	RunID     string `json:"run_id"`
	Initiator string `json:"initiator"` // "api" (UI) | "cli" | ...
	StartedAt string `json:"started_at"`
}

// CloseOrphanedBenchmarks finalizes baseline runs left in 'running' by an aborted
// process (crash, SIGKILL, daemon restart) — those never ran their CompleteBaselineRun
// cleanup, so without this they linger as a false in-flight run that the cross-process
// dedup would (until they age out) block on, and they pollute the run history. A
// 'running' row older than staleAfter is marked 'canceled' with a note. Returns the
// number closed. Safe to call from any process: it only touches rows older than the
// staleness window, so a genuinely in-flight run (recent) is never closed out from
// under itself. (A heartbeat would let this be tighter; staleness is the current bound.)
func CloseOrphanedBenchmarks(ctx context.Context, store *Store, staleAfter time.Duration) (int64, error) {
	res, err := store.ExecContext(ctx,
		`UPDATE baseline_runs
		    SET status = 'canceled',
		        finished_at = datetime('now'),
		        notes = TRIM(COALESCE(notes, '') || ' [auto-closed: aborted/orphaned, process did not finalize]')
		  WHERE status = 'running'
		    AND started_at < datetime('now', ?)`,
		fmt.Sprintf("-%d seconds", int(staleAfter.Seconds())),
	)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// CloseDaemonOrphanedBenchmarks closes baseline runs left 'running' by a previous
// daemon instance. The dashboard exercise goroutine runs on a background context, so a
// daemon restart or crash mid-exercise orphans the run regardless of age (the
// staleness-based CloseOrphanedBenchmarks would not catch it for 30m). Within one
// state.db only the daemon writes 'api'-initiated runs, so at startup every 'api'
// 'running' row is from a dead daemon and safe to close immediately; a concurrent CLI
// run is 'cli'-initiated and left untouched. Call once at daemon startup.
func CloseDaemonOrphanedBenchmarks(ctx context.Context, store *Store) (int64, error) {
	res, err := store.ExecContext(ctx,
		`UPDATE baseline_runs
		    SET status = 'canceled',
		        finished_at = datetime('now'),
		        notes = TRIM(COALESCE(notes, '') || ' [auto-closed: daemon restart, exercise did not finalize]')
		  WHERE status = 'running' AND initiator = 'api'`)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// RunningBenchmarks returns, keyed by model, the in-flight (non-stale) baseline run
// that includes it — shared cross-process state so the UI and CLI can see each
// other's benchmarks and reject a duplicate. A 'running' row older than staleAfter is
// treated as abandoned (crashed process) and excluded; pass DefaultBenchmarkStaleAfter
// for the standard window. When two non-stale runs cover the same model, the most
// recent wins (newest started_at).
func RunningBenchmarks(ctx context.Context, store *Store, staleAfter time.Duration) (map[string]RunningBenchmark, error) {
	rows, err := store.QueryContext(ctx,
		`SELECT run_id, initiator, models_json, started_at
		   FROM baseline_runs
		  WHERE status = 'running'
		    AND started_at >= datetime('now', ?)
		  ORDER BY started_at ASC`,
		fmt.Sprintf("-%d seconds", int(staleAfter.Seconds())),
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := map[string]RunningBenchmark{}
	for rows.Next() {
		var runID, initiator, modelsJSON, startedAt string
		if err := rows.Scan(&runID, &initiator, &modelsJSON, &startedAt); err != nil {
			return nil, err
		}
		var models []string
		if err := json.Unmarshal([]byte(modelsJSON), &models); err != nil {
			continue // a malformed row should not break duplicate detection
		}
		for _, m := range models {
			// ORDER BY started_at ASC means a later (newer) run overwrites here, so
			// the retained entry is the most recent in-flight run for the model.
			out[m] = RunningBenchmark{Model: m, RunID: runID, Initiator: initiator, StartedAt: startedAt}
		}
	}
	return out, rows.Err()
}

// HasRunningBenchmark reports whether any non-stale baseline_runs row is currently
// in 'running' state. A run stays live while its started_at is within staleAfter OR
// while it has recorded an exercise_results row within staleAfter (so long local-model
// exercise runs that exceed 30 minutes remain visible to daemon background loops until
// CompleteBaselineRun marks them finished).
func HasRunningBenchmark(ctx context.Context, store *Store, staleAfter time.Duration) bool {
	if store == nil {
		return false
	}
	if staleAfter <= 0 {
		staleAfter = DefaultBenchmarkStaleAfter
	}
	window := fmt.Sprintf("-%d seconds", int(staleAfter.Seconds()))
	var found int
	err := store.QueryRowContext(ctx,
		`SELECT 1
		   FROM baseline_runs br
		  WHERE br.status = 'running'
		    AND (
		        br.started_at >= datetime('now', ?)
		        OR EXISTS (
		            SELECT 1
		              FROM exercise_results er
		             WHERE er.run_id = br.run_id
		               AND er.created_at >= datetime('now', ?)
		        )
		    )
		  LIMIT 1`,
		window, window,
	).Scan(&found)
	return err == nil && found == 1
}
