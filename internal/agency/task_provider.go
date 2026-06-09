package agency

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"roboticus/internal/core"
)

type taskQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// TaskProvider converts durable task state into agency candidates. It observes
// tasks only; execution remains policy-gated and pipeline-owned.
type TaskProvider struct {
	q taskQuerier
}

func NewTaskProvider(q taskQuerier) *TaskProvider {
	return &TaskProvider{q: q}
}

const (
	// agencyTaskCooldown prevents the runaway re-discovery loop: once the agency
	// has acted on a task, it is not re-selected as a candidate until the cooldown
	// elapses. Without this, a high-priority pending task (priority >= 7) is
	// re-picked on EVERY tick — the failure that churned a stale revenue task
	// hundreds of times a day.
	agencyTaskCooldown = "-6 hours"
	// agencyTaskMaxDelegations caps total agency delegations per task so a task
	// that never resolves is eventually dropped instead of churned forever.
	agencyTaskMaxDelegations = 12
)

func (p *TaskProvider) ProviderName() string {
	return "tasks"
}

func (p *TaskProvider) Candidates(ctx context.Context, cfg core.AgencyConfig) ([]CandidateAction, error) {
	if p == nil || p.q == nil || !contains(cfg.AllowedScopes, "tasks") {
		return nil, nil
	}

	rows, err := p.q.QueryContext(ctx, `
SELECT id, title, COALESCE(description, ''), status, priority, source, updated_at
FROM tasks t
WHERE status IN ('pending', 'in_progress', 'blocked')
  AND (
    status = 'blocked'
    OR priority >= 7
    OR updated_at <= datetime('now', '-1 day')
  )
  -- Backoff: do not re-select a task the agency acted on within the cooldown
  -- window, and never re-select a task already delegated many times without
  -- resolution. Prevents re-discovering the same task on every tick.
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
LIMIT 20`, agencyTaskCooldown, agencyTaskMaxDelegations)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var candidates []CandidateAction
	for rows.Next() {
		var id, title, description, status, source, updatedAt string
		var priority int
		if err := rows.Scan(&id, &title, &description, &status, &priority, &source, &updatedAt); err != nil {
			return nil, err
		}
		actionClass := "summarize"
		risk := "low"
		summary := fmt.Sprintf("Summarize stale or high-priority task %q and identify the next safe step.", title)
		if status == "blocked" {
			actionClass = "diagnose"
			risk = "medium"
			summary = fmt.Sprintf("Diagnose blocked task %q and identify what evidence or permission is missing.", title)
		}
		candidates = append(candidates, CandidateAction{
			ID:                 "task-" + actionClass + "-" + id,
			Summary:            summary,
			Scope:              "tasks",
			ActionClass:        actionClass,
			MinimumAgencyLevel: taskMinimumAgencyLevel(status),
			Risk:               risk,
			EvidenceRefs:       taskEvidenceRefs(id, status, priority, source, updatedAt, description),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return candidates, nil
}

func taskMinimumAgencyLevel(status string) string {
	if status == "blocked" {
		return core.AgencyLevelConservative
	}
	return core.AgencyLevelBalanced
}

func taskEvidenceRefs(id, status string, priority int, source, updatedAt, description string) []string {
	refs := []string{"task:" + id, "status:" + status, fmt.Sprintf("priority:%d", priority)}
	if strings.TrimSpace(source) != "" {
		refs = append(refs, "source:"+strings.TrimSpace(source))
	}
	if strings.TrimSpace(updatedAt) != "" {
		refs = append(refs, "updated_at:"+strings.TrimSpace(updatedAt))
	}
	if strings.TrimSpace(description) != "" {
		refs = append(refs, "description_present:true")
	}
	return refs
}
