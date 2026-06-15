package agency

import (
	"context"
	"fmt"
	"strings"

	"roboticus/internal/core"
)

// schedulerSource is the narrow, consumer-declared port the scheduler provider
// depends on: it receives typed rows, never *sql.Rows or raw SQL.
type schedulerSource interface {
	AttentionScheduler(ctx context.Context) ([]core.AgencySchedulerRow, error)
}

// SchedulerProvider turns scheduler state into agency candidates. It only
// observes durable cron state; queueing or executing jobs remains a separate
// policy-gated pipeline action.
type SchedulerProvider struct {
	q schedulerSource
}

func NewSchedulerProvider(q schedulerSource) *SchedulerProvider {
	return &SchedulerProvider{q: q}
}

func (p *SchedulerProvider) ProviderName() string {
	return "scheduler"
}

func (p *SchedulerProvider) Candidates(ctx context.Context, cfg core.AgencyConfig) ([]CandidateAction, error) {
	if p == nil || p.q == nil || !contains(cfg.AllowedScopes, "scheduler") {
		return nil, nil
	}

	jobs, err := p.q.AttentionScheduler(ctx)
	if err != nil {
		return nil, err
	}

	var candidates []CandidateAction
	for _, job := range jobs {
		id, name, lastStatus, nextRunAt, lastError := job.ID, job.Name, job.LastStatus, job.NextRunAt, job.LastError
		consecutiveErrors := job.ConsecutiveErrors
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
