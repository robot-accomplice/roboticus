package agency

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"roboticus/internal/core"
)

type memoryQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// MemoryProvider turns durable executive and high-importance memory state into
// safe proactive candidates. It observes memory only; execution remains
// policy-gated and pipeline-owned.
type MemoryProvider struct {
	q memoryQuerier
}

func NewMemoryProvider(q memoryQuerier) *MemoryProvider {
	return &MemoryProvider{q: q}
}

func (p *MemoryProvider) ProviderName() string {
	return "memory"
}

func (p *MemoryProvider) Candidates(ctx context.Context, cfg core.AgencyConfig) ([]CandidateAction, error) {
	if p == nil || p.q == nil || !contains(cfg.AllowedScopes, "memory") {
		return nil, nil
	}

	rows, err := p.q.QueryContext(ctx, `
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

	var candidates []CandidateAction
	for rows.Next() {
		var id, sessionID, entryType, content, taskID, createdAt string
		var importance int
		if err := rows.Scan(&id, &sessionID, &entryType, &content, &importance, &taskID, &createdAt); err != nil {
			return nil, err
		}
		candidates = append(candidates, memoryCandidate(id, sessionID, entryType, content, taskID, importance, createdAt))
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return candidates, nil
}

func memoryCandidate(id, sessionID, entryType, content, taskID string, importance int, createdAt string) CandidateAction {
	actionClass := "summarize"
	minimumLevel := core.AgencyLevelProactive
	summary := fmt.Sprintf("Summarize high-importance memory %q and identify any safe follow-up.", memoryPreview(content))
	if entryType == "unresolved_question" {
		actionClass = "diagnose"
		minimumLevel = core.AgencyLevelConservative
		summary = fmt.Sprintf("Inspect unresolved question %q and identify what evidence or user input is still missing.", memoryPreview(content))
	}
	return CandidateAction{
		ID:                 "memory-" + actionClass + "-" + id,
		Summary:            summary,
		Scope:              "memory",
		ActionClass:        actionClass,
		MinimumAgencyLevel: minimumLevel,
		Risk:               "low",
		EvidenceRefs:       memoryEvidenceRefs(id, sessionID, entryType, taskID, importance, createdAt),
	}
}

func memoryEvidenceRefs(id, sessionID, entryType, taskID string, importance int, createdAt string) []string {
	refs := []string{"working_memory:" + id, "entry_type:" + entryType, fmt.Sprintf("importance:%d", importance)}
	if strings.TrimSpace(sessionID) != "" {
		refs = append(refs, "session:"+strings.TrimSpace(sessionID))
	}
	if strings.TrimSpace(taskID) != "" {
		refs = append(refs, "task:"+strings.TrimSpace(taskID))
	}
	if strings.TrimSpace(createdAt) != "" {
		refs = append(refs, "created_at:"+strings.TrimSpace(createdAt))
	}
	return refs
}

func memoryPreview(content string) string {
	content = strings.Join(strings.Fields(content), " ")
	const maxPreview = 80
	if len(content) <= maxPreview {
		return content
	}
	return content[:maxPreview-3] + "..."
}
