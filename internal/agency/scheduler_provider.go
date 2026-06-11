package agency

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"roboticus/internal/core"
)

type schedulerQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// SchedulerProvider turns scheduler state into agency candidates. It only
// observes durable cron state; queueing or executing jobs remains a separate
// policy-gated pipeline action.
type SchedulerProvider struct {
	q schedulerQuerier
}

func NewSchedulerProvider(q schedulerQuerier) *SchedulerProvider {
	return &SchedulerProvider{q: q}
}

func (p *SchedulerProvider) ProviderName() string {
	return "scheduler"
}

func (p *SchedulerProvider) Candidates(ctx context.Context, cfg core.AgencyConfig) ([]CandidateAction, error) {
	if p == nil || p.q == nil || !contains(cfg.AllowedScopes, "scheduler") {
		return nil, nil
	}

	rows, err := p.q.QueryContext(ctx, `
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

	var candidates []CandidateAction
	for rows.Next() {
		var id, name, lastStatus, nextRunAt, lastError string
		var consecutiveErrors int
		if err := rows.Scan(&id, &name, &lastStatus, &nextRunAt, &consecutiveErrors, &lastError); err != nil {
			return nil, err
		}
		if consecutiveErrors > 0 || lastStatus == "failed" || lastStatus == "error" {
			candidates = append(candidates, CandidateAction{
				ID:                 "scheduler-diagnose-" + id,
				Summary:            fmt.Sprintf("Investigate scheduler job %q because it has failed or accumulated errors.", name),
				Scope:              "scheduler",
				ActionClass:        "diagnose",
				MinimumAgencyLevel: core.AgencyLevelConservative,
				Risk:               "low",
				EvidenceRefs:       schedulerEvidenceRefs(id, lastStatus, nextRunAt, consecutiveErrors, lastError),
			})
			continue
		}
		candidates = append(candidates, CandidateAction{
			ID:                 "scheduler-catchup-" + id,
			Summary:            fmt.Sprintf("Queue scheduler job %q for immediate pickup because it appears due or missed.", name),
			Scope:              "scheduler",
			ActionClass:        "queue_scheduler_job",
			MinimumAgencyLevel: core.AgencyLevelBalanced,
			Risk:               "medium",
			EvidenceRefs:       schedulerEvidenceRefs(id, lastStatus, nextRunAt, consecutiveErrors, lastError),
			RequiresWrite:      true,
			ExternalEffect:     true,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return candidates, nil
}

func schedulerEvidenceRefs(id, lastStatus, nextRunAt string, consecutiveErrors int, lastError string) []string {
	refs := []string{"cron_job:" + id}
	if strings.TrimSpace(lastStatus) != "" {
		refs = append(refs, "last_status:"+lastStatus)
	}
	if strings.TrimSpace(nextRunAt) != "" {
		refs = append(refs, "next_run_at:"+nextRunAt)
	}
	if consecutiveErrors > 0 {
		refs = append(refs, fmt.Sprintf("consecutive_errors:%d", consecutiveErrors))
	}
	if strings.TrimSpace(lastError) != "" {
		refs = append(refs, "last_error:"+strings.TrimSpace(lastError))
	}
	return refs
}
