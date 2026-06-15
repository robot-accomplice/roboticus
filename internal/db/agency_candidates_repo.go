package db

import (
	"context"

	"roboticus/internal/core"
)

// agency_candidates_repo.go owns the SQL that selects durable state the agency
// OBSERVES to propose proactive candidates. It lives in the persistence layer so
// the autonomy decision layer (internal/agency) consumes typed core row DTOs
// through a narrow interface instead of reaching across the DB boundary with
// *sql.Rows. These reads only observe; execution stays policy-gated and
// pipeline-owned. The row types live in core so neither db nor agency imports
// the other.

// AgencyCandidateRepository reads agency-observable durable state.
type AgencyCandidateRepository struct {
	q Querier
}

// NewAgencyCandidateRepository creates an agency candidate-source repository.
func NewAgencyCandidateRepository(q Querier) *AgencyCandidateRepository {
	return &AgencyCandidateRepository{q: q}
}

// StaleOrPriorityTasks returns pending/blocked/in-progress tasks that are stale
// or high-priority, excluding ones acted on within the cooldown or delegated
// past the cap (the backoff that prevents re-discovering the same task each tick).
func (r *AgencyCandidateRepository) StaleOrPriorityTasks(ctx context.Context, cooldown string, maxDelegations int) ([]core.AgencyTaskRow, error) {
	rows, err := r.q.QueryContext(ctx, `
SELECT id, title, COALESCE(description, ''), status, priority, source, updated_at
FROM tasks t
WHERE status IN ('pending', 'in_progress', 'blocked')
  AND (
    status = 'blocked'
    OR priority >= 7
    OR updated_at <= datetime('now', '-1 day')
  )
  AND NOT EXISTS (
    SELECT 1 FROM agency_decisions ad
    WHERE ad.candidate_id LIKE '%' || t.id
      AND ad.created_at > datetime('now', ?)
  )
  AND (
    SELECT COUNT(*) FROM agency_decisions ad2
    WHERE ad2.candidate_id LIKE '%' || t.id
  ) < ?
ORDER BY
  CASE status WHEN 'blocked' THEN 0 WHEN 'in_progress' THEN 1 ELSE 2 END,
  priority DESC,
  updated_at ASC
LIMIT 20`, cooldown, maxDelegations)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []core.AgencyTaskRow
	for rows.Next() {
		var t core.AgencyTaskRow
		if err := rows.Scan(&t.ID, &t.Title, &t.Description, &t.Status, &t.Priority, &t.Source, &t.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ProactiveMemory returns executive/high-importance working-memory entries the
// agency may turn into safe proactive candidates.
func (r *AgencyCandidateRepository) ProactiveMemory(ctx context.Context) ([]core.AgencyMemoryRow, error) {
	rows, err := r.q.QueryContext(ctx, `
SELECT id, session_id, entry_type, content, importance, COALESCE(task_id, ''), created_at
FROM working_memory
WHERE entry_type IN ('unresolved_question', 'plan', 'stopping_criteria')
   OR (importance >= 8 AND created_at <= datetime('now', '-1 day'))
ORDER BY
  CASE entry_type
    WHEN 'unresolved_question' THEN 0
    WHEN 'plan' THEN 1
    WHEN 'stopping_criteria' THEN 2
    ELSE 3
  END,
  importance DESC,
  created_at ASC
LIMIT 20`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []core.AgencyMemoryRow
	for rows.Next() {
		var m core.AgencyMemoryRow
		if err := rows.Scan(&m.ID, &m.SessionID, &m.EntryType, &m.Content, &m.Importance, &m.TaskID, &m.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// AttentionScheduler returns enabled cron jobs that appear due or in error.
func (r *AgencyCandidateRepository) AttentionScheduler(ctx context.Context) ([]core.AgencySchedulerRow, error) {
	rows, err := r.q.QueryContext(ctx, `
SELECT id, name, COALESCE(last_status, ''), COALESCE(next_run_at, ''), consecutive_errors, COALESCE(last_error, '')
FROM cron_jobs
WHERE enabled = 1
  AND (
    next_run_at <= datetime('now')
    OR consecutive_errors > 0
    OR COALESCE(last_status, '') IN ('failed', 'error')
  )
ORDER BY
  CASE WHEN consecutive_errors > 0 OR COALESCE(last_status, '') IN ('failed', 'error') THEN 0 ELSE 1 END,
  COALESCE(next_run_at, '') ASC
LIMIT 20`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []core.AgencySchedulerRow
	for rows.Next() {
		var s core.AgencySchedulerRow
		if err := rows.Scan(&s.ID, &s.Name, &s.LastStatus, &s.NextRunAt, &s.ConsecutiveErrors, &s.LastError); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
