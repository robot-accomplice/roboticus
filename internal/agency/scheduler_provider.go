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

	// When the SCHEDULER is broken rather than any individual job, every job fails at
	// once. Emitting per-job work then produces one diagnostic action per failure,
	// each of which needs the same broken scheduler to run, so the queue grows
	// without bound and buries the one finding that matters. Triage the runner first
	// and hold all other scheduler activity until it is resolved.
	if failing := failingJobCount(jobs); failing >= schedulerSystemicFailureThreshold {
		return []CandidateAction{{
			ID:                 "scheduler-health-triage",
			Summary:            fmt.Sprintf("Triage scheduler health: %d of %d jobs needing attention are failing, which points at the scheduler itself rather than any one job. Other scheduler actions are withheld until this is resolved.", failing, len(jobs)),
			Scope:              "scheduler",
			ActionClass:        "diagnose",
			MinimumAgencyLevel: core.AgencyLevelConservative,
			Risk:               "low",
			EvidenceRefs:       schedulerSystemicEvidenceRefs(jobs, failing),
		}}, nil
	}

	var candidates []CandidateAction
	for _, job := range jobs {
		id, name, lastStatus, nextRunAt, lastError := job.ID, job.Name, job.LastStatus, job.NextRunAt, job.LastError
		consecutiveErrors := job.ConsecutiveErrors
		if schedulerJobIsFailing(job) {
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

// schedulerSystemicFailureThreshold is the number of simultaneously failing jobs
// that reads as the SCHEDULER being broken rather than the jobs being individually
// unlucky. Independent jobs rarely fail in lockstep, so three at once points at the
// shared runner they all depend on. Below it, per-job diagnosis is still the right
// granularity and a single failure should not silence it.
const schedulerSystemicFailureThreshold = 3

// schedulerJobIsFailing is the single definition of a failing job, shared by the
// systemic count and the per-job branch so the two can never disagree about which
// jobs the triage action is speaking for.
func schedulerJobIsFailing(job core.AgencySchedulerRow) bool {
	return job.ConsecutiveErrors > 0 || job.LastStatus == "failed" || job.LastStatus == "error"
}

func failingJobCount(jobs []core.AgencySchedulerRow) int {
	n := 0
	for _, job := range jobs {
		if schedulerJobIsFailing(job) {
			n++
		}
	}
	return n
}

// schedulerSystemicEvidenceRefs names the failing jobs so the triage action can be
// acted on without re-querying, capped because the evidence exists to identify the
// pattern rather than to enumerate every casualty of it.
func schedulerSystemicEvidenceRefs(jobs []core.AgencySchedulerRow, failing int) []string {
	refs := []string{
		fmt.Sprintf("failing_jobs:%d", failing),
		fmt.Sprintf("jobs_needing_attention:%d", len(jobs)),
	}
	for _, job := range jobs {
		if len(refs) >= schedulerSystemicEvidenceCap {
			refs = append(refs, fmt.Sprintf("...and %d more", failing-(schedulerSystemicEvidenceCap-2)))
			break
		}
		if schedulerJobIsFailing(job) {
			refs = append(refs, "cron_job:"+job.ID)
		}
	}
	return refs
}

// schedulerSystemicEvidenceCap bounds the evidence list so a scheduler failing
// hundreds of jobs cannot produce an unreadable action summary, the same
// unbounded-growth problem the triage action exists to prevent.
const schedulerSystemicEvidenceCap = 12
