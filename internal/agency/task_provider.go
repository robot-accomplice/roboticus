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

func (p *TaskProvider) ProviderName() string {
	return "tasks"
}

func (p *TaskProvider) Candidates(ctx context.Context, cfg core.AgencyConfig) ([]CandidateAction, error) {
	if p == nil || p.q == nil || !contains(cfg.AllowedScopes, "tasks") {
		return nil, nil
	}

	rows, err := p.q.QueryContext(ctx, `
SELECT id, title, COALESCE(description, ''), status, priority, source, updated_at
FROM tasks
WHERE status IN ('pending', 'in_progress', 'blocked')
  AND (
    status = 'blocked'
    OR priority >= 7
    OR updated_at <= datetime('now', '-1 day')
  )
ORDER BY
  CASE status WHEN 'blocked' THEN 0 WHEN 'in_progress' THEN 1 ELSE 2 END,
  priority DESC,
  updated_at ASC
LIMIT 20`)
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
