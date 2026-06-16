package agency

import (
	"context"
	"fmt"
	"strings"

	"roboticus/internal/core"
)

// taskSource is the narrow, consumer-declared port the task provider depends on:
// it receives typed rows, never *sql.Rows or raw SQL.
type taskSource interface {
	StaleOrPriorityTasks(ctx context.Context, cooldown string, maxDelegations int) ([]core.AgencyTaskRow, error)
}

// TaskProvider converts durable task state into agency candidates. It observes
// tasks only; execution remains policy-gated and pipeline-owned.
type TaskProvider struct {
	q taskSource
}

func NewTaskProvider(q taskSource) *TaskProvider {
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

	tasks, err := p.q.StaleOrPriorityTasks(ctx, agencyTaskCooldown, agencyTaskMaxDelegations)
	if err != nil {
		return nil, err
	}

	var candidates []CandidateAction
	for _, t := range tasks {
		actionClass := "summarize"
		risk := "low"
		summary := fmt.Sprintf("Summarize stale or high-priority task %q and identify the next safe step.", t.Title)
		if t.Status == "blocked" {
			actionClass = "diagnose"
			risk = "medium"
			summary = fmt.Sprintf("Diagnose blocked task %q and identify what evidence or permission is missing.", t.Title)
		}
		candidates = append(candidates, CandidateAction{
			ID:                 "task-" + actionClass + "-" + t.ID,
			Summary:            summary,
			Scope:              "tasks",
			ActionClass:        actionClass,
			MinimumAgencyLevel: taskMinimumAgencyLevel(t.Status),
			Risk:               risk,
			EvidenceRefs:       taskEvidenceRefs(t.ID, t.Status, t.Priority, t.Source, t.UpdatedAt, t.Description),
		})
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
