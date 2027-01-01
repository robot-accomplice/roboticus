package db

import (
	"context"
	"time"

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

// proactiveMemorySQL selects executive/high-importance working-memory entries the
// agency may turn into safe proactive candidates. It surfaces SIGNAL, not raw
// backlog volume:
//
//   - The executive-entry branch (unresolved_question / plan / stopping_criteria)
//     now requires recency within a window AND an importance floor. Before this it
//     was UNCONDITIONAL and surfaced the raw top-N by importance, so 2829 stale
//     unresolved_question rows nagged every cadence tick (RCA 2026-06-11).
//   - The high-importance branch (any other entry type, importance >= 8, older than
//     a day) is preserved from the original query — a distinct durable-fact signal
//     class, already bounded by importance.
//   - BOTH branches exclude any entry whose agency candidate already exhausted its
//     executed-attempt budget or was parked — the same accounting the park gate
//     (ExecutedAttemptCount) and repairAgencyChurnArtifacts use, keyed on the
//     'memory-<action_class>-<id>' candidate id (action_class is 'diagnose' for
//     unresolved_question, 'summarize' otherwise, mirroring memoryCandidate).
//
// Set-based: the exhausted/parked check is a single GROUP BY aggregation over
// agency_decisions joined once to the candidate rows, not a per-row correlated
// scan on the large, contended working_memory table (guarded by
// TestProactiveMemory_PlanHasNoCorrelatedSubquery, mirroring the window-function
// discipline in dedupToolFactAccretionSQL).
//
// Ranking is a composite recency+importance signal, not raw importance alone, so a
// fresh moderately-important entry outranks a near-stale very-important one.
//
// Bind order: importanceFloor, recencyDays, maxCandidateAttempts, limit.
const proactiveMemorySQL = `
WITH candidate AS (
  SELECT id, session_id, entry_type, content, importance, COALESCE(task_id, '') AS task_id, created_at,
         CASE WHEN entry_type = 'unresolved_question' THEN 'diagnose' ELSE 'summarize' END AS action_class,
         CAST((julianday('now') - julianday(created_at)) AS REAL) AS age_days
  FROM working_memory
  WHERE (
          entry_type IN ('unresolved_question', 'plan', 'stopping_criteria')
          AND importance >= ?
          AND created_at >= datetime('now', '-' || ? || ' days')
        )
     OR (
          entry_type NOT IN ('unresolved_question', 'plan', 'stopping_criteria')
          AND importance >= 8
          AND created_at <= datetime('now', '-1 day')
        )
),
attempts AS (
  SELECT candidate_id,
         SUM(CASE WHEN outcome IN ('executed', 'execution_failed', 'delegated') THEN 1 ELSE 0 END) AS executed,
         SUM(CASE WHEN outcome = 'parked' THEN 1 ELSE 0 END) AS parked
  FROM agency_decisions
  GROUP BY candidate_id
)
SELECT c.id, c.session_id, c.entry_type, c.content, c.importance, c.task_id, c.created_at
FROM candidate c
LEFT JOIN sessions s ON s.id = c.session_id
LEFT JOIN attempts a ON a.candidate_id = 'memory-' || c.action_class || '-' || c.id
WHERE (c.session_id = '' OR s.id IS NOT NULL)
  AND COALESCE(a.executed, 0) < ?
  AND COALESCE(a.parked, 0) = 0
ORDER BY
  CASE c.entry_type
    WHEN 'unresolved_question' THEN 0
    WHEN 'plan' THEN 1
    WHEN 'stopping_criteria' THEN 2
    ELSE 3
  END,
  (c.importance - c.age_days) DESC,
  c.created_at DESC
LIMIT ?`

// ProactiveMemory returns recent, signal-bearing executive working-memory entries
// (plus durable high-importance facts) the agency may turn into safe proactive
// candidates, excluding ones whose candidate already exhausted its attempt budget
// or was parked.
func (r *AgencyCandidateRepository) ProactiveMemory(ctx context.Context) ([]core.AgencyMemoryRow, error) {
	rows, err := r.q.QueryContext(ctx, proactiveMemorySQL,
		core.AgencyProactiveMemoryImportanceFloor,
		core.AgencyProactiveMemoryRecencyDays,
		core.DefaultAgencyMaxCandidateAttempts,
		core.AgencyMemoryCandidateLimit)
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

// dormantContactsSQL selects relationship_memory entries the agency may surface
// as a "consider reaching out" observation: contacts interacted with often but
// not recently. It surfaces SIGNAL, not raw contact volume:
//
//   - A dormancy floor: last_interaction must be older than the threshold (a
//     recent contact needs no nudge) AND non-empty (an entry that was never
//     interacted with has no dormancy to measure).
//   - An interaction floor: interaction_count must clear a minimum, so a one-off
//     contact the operator never built a relationship with is excluded.
//   - Exclusion of any entry whose dormant-contact candidate already exhausted
//     its executed-attempt budget or was parked — the SAME accounting the park
//     gate (ExecutedAttemptCount) uses, keyed on the 'relationship-observe-<id>'
//     candidate id (action_class 'observe', mirroring relationshipCandidate).
//
// Set-based: the exhausted/parked check is a single GROUP BY aggregation over
// agency_decisions LEFT JOINed once to the candidate rows, not a per-row
// correlated scan (guarded by TestDormantContacts_PlanHasNoCorrelatedSubquery,
// mirroring proactiveMemorySQL).
//
// Salience ranking is a composite of relationship weight and dormancy depth: a
// contact interacted with often (trust + interaction_count) that has gone dark
// the longest ranks highest, so the operator sees the most-missed contact first.
//
// Bind order: dormancyDays, minInteractions, maxCandidateAttempts, limit.
const dormantContactsSQL = `
WITH candidate AS (
  SELECT id, entity_id, COALESCE(entity_name, '') AS entity_name, trust_score, interaction_count,
         last_interaction,
         CAST((julianday('now') - julianday(last_interaction)) AS INTEGER) AS dormancy_days
  FROM relationship_memory
  WHERE last_interaction IS NOT NULL
    AND TRIM(last_interaction) <> ''
    AND last_interaction <= datetime('now', '-' || ? || ' days')
    AND interaction_count >= ?
),
attempts AS (
  SELECT candidate_id,
         SUM(CASE WHEN outcome IN ('executed', 'execution_failed', 'delegated') THEN 1 ELSE 0 END) AS executed,
         SUM(CASE WHEN outcome = 'parked' THEN 1 ELSE 0 END) AS parked
  FROM agency_decisions
  GROUP BY candidate_id
)
SELECT c.id, c.entity_id, c.entity_name, c.trust_score, c.interaction_count, c.last_interaction, c.dormancy_days
FROM candidate c
LEFT JOIN attempts a ON a.candidate_id = 'relationship-observe-' || c.id
WHERE COALESCE(a.executed, 0) < ?
  AND COALESCE(a.parked, 0) = 0
ORDER BY
  (c.trust_score * c.interaction_count * c.dormancy_days) DESC,
  c.dormancy_days DESC
LIMIT ?`

// DormantContacts returns relationship_memory entries the agency may surface as a
// "consider reaching out" observation (interacted with often, not recently),
// salience-ranked and capped, excluding ones whose candidate already exhausted
// its attempt budget or was parked.
func (r *AgencyCandidateRepository) DormantContacts(ctx context.Context) ([]core.AgencyDormantContactRow, error) {
	rows, err := r.q.QueryContext(ctx, dormantContactsSQL,
		core.AgencyDormantContactDays,
		core.AgencyDormantContactMinInteractions,
		core.DefaultAgencyMaxCandidateAttempts,
		core.AgencyDormantContactLimit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []core.AgencyDormantContactRow
	for rows.Next() {
		var c core.AgencyDormantContactRow
		if err := rows.Scan(&c.ID, &c.EntityID, &c.EntityName, &c.TrustScore, &c.InteractionCount, &c.LastInteraction, &c.DormancyDays); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// AttentionScheduler returns enabled cron jobs that appear due or in error.
func (r *AgencyCandidateRepository) AttentionScheduler(ctx context.Context) ([]core.AgencySchedulerRow, error) {
	rows, err := r.q.QueryContext(ctx, `
SELECT id, name, COALESCE(last_status, ''), next_run_at, consecutive_errors, COALESCE(last_error, '')
FROM cron_jobs
WHERE enabled = 1
  AND (
    next_run_at <= ?
    OR consecutive_errors > 0
    OR COALESCE(last_status, '') IN ('failed', 'error')
  )
ORDER BY
  CASE WHEN consecutive_errors > 0 OR COALESCE(last_status, '') IN ('failed', 'error') THEN 0 ELSE 1 END,
  COALESCE(next_run_at, 0) ASC
LIMIT 20`, EpochMs(time.Now()))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []core.AgencySchedulerRow
	for rows.Next() {
		var s core.AgencySchedulerRow
		var nextRunAt *int64
		if err := rows.Scan(&s.ID, &s.Name, &s.LastStatus, &nextRunAt, &s.ConsecutiveErrors, &s.LastError); err != nil {
			return nil, err
		}
		s.NextRunAt = EpochMsText(nextRunAt)
		out = append(out, s)
	}
	return out, rows.Err()
}
