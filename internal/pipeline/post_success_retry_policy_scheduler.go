// Code organization: part of package pipeline, split from post_success_retry_policy.go (~500-line cap).
package pipeline

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

func projectSchedulerInventoryResultFromEvidence(content string, ctx *GuardContext) (string, bool) {
	if ctx == nil || !schedulerInventoryProjectionContext(ctx) {
		return "", false
	}
	evidence := schedulerInventoryEvidence(ctx)
	if len(evidence) == 0 {
		return "", false
	}
	if schedulerInventoryContentIsSufficient(content, ctx, evidence) {
		return "", false
	}
	return formatSchedulerInventoryOutcome(evidence), true
}

type schedulerInventoryJobEvidence struct {
	Name     string
	Schedule string
	Task     string
}

func schedulerInventoryProjectionContext(ctx *GuardContext) bool {
	if len(schedulerInventoryEvidenceFromToolResults(ctx.ToolResults)) > 0 {
		return true
	}
	lowerPrompt := strings.ToLower(ctx.UserPrompt)
	if looksLikeSchedulingTask(lowerPrompt) {
		return true
	}
	if !containsAnyMarker(lowerPrompt, []string{
		"different things", "redundant", "duplicates", "duplicate", "overlap",
		"each of them", "those jobs", "these jobs", "they don't", "they do not",
	}) {
		return false
	}
	prior := strings.ToLower(strings.Join(ctx.PriorAssistantMessages, "\n"))
	return containsAnyMarker(prior, []string{"cron job", "cron jobs", "schedule", "scheduled"})
}

func schedulerInventoryEvidence(ctx *GuardContext) []schedulerInventoryJobEvidence {
	evidence := schedulerInventoryEvidenceFromToolResults(ctx.ToolResults)
	if len(evidence) > 0 {
		return evidence
	}
	return schedulerInventoryEvidenceFromPriorAssistant(ctx.PriorAssistantMessages)
}

func schedulerInventoryEvidenceFromToolResults(results []ToolResultEntry) []schedulerInventoryJobEvidence {
	var jobs []schedulerInventoryJobEvidence
	for _, tr := range results {
		if !strings.EqualFold(strings.TrimSpace(tr.ToolName), "cron") || toolResultSignalsFailure(tr) {
			continue
		}
		jobs = append(jobs, parseCronToolJobs(tr.Output)...)
	}
	return dedupeSchedulerInventoryJobs(jobs)
}

func parseCronToolJobs(output string) []schedulerInventoryJobEvidence {
	raw := strings.TrimSpace(output)
	if raw == "" {
		return nil
	}
	start := strings.Index(raw, "[")
	end := strings.LastIndex(raw, "]")
	if start >= 0 && end > start {
		raw = raw[start : end+1]
	}
	var rows []struct {
		Name     string `json:"name"`
		Schedule string `json:"schedule"`
		Task     string `json:"task"`
		Payload  string `json:"payload"`
		Enabled  bool   `json:"enabled"`
	}
	if err := json.Unmarshal([]byte(raw), &rows); err != nil {
		return nil
	}
	jobs := make([]schedulerInventoryJobEvidence, 0, len(rows))
	for _, row := range rows {
		name := strings.TrimSpace(row.Name)
		if name == "" {
			continue
		}
		task := strings.TrimSpace(row.Task)
		if task == "" {
			task = strings.TrimSpace(row.Payload)
		}
		jobs = append(jobs, schedulerInventoryJobEvidence{
			Name:     name,
			Schedule: strings.TrimSpace(row.Schedule),
			Task:     task,
		})
	}
	return jobs
}

func schedulerInventoryEvidenceFromPriorAssistant(messages []string) []schedulerInventoryJobEvidence {
	var jobs []schedulerInventoryJobEvidence
	for _, msg := range messages {
		lower := strings.ToLower(msg)
		if !containsAnyMarker(lower, []string{"cron job", "cron jobs", "schedule", "scheduled"}) {
			continue
		}
		for _, match := range inlineCodeIdentifierRe.FindAllStringSubmatch(msg, -1) {
			if len(match) < 2 {
				continue
			}
			name := strings.TrimSpace(match[1])
			if !looksLikeCronInventoryIdentifier(name) {
				continue
			}
			jobs = append(jobs, schedulerInventoryJobEvidence{Name: name})
		}
	}
	return dedupeSchedulerInventoryJobs(jobs)
}

func dedupeSchedulerInventoryJobs(jobs []schedulerInventoryJobEvidence) []schedulerInventoryJobEvidence {
	seen := map[string]struct{}{}
	deduped := make([]schedulerInventoryJobEvidence, 0, len(jobs))
	for _, job := range jobs {
		name := strings.TrimSpace(job.Name)
		if name == "" {
			continue
		}
		key := strings.ToLower(name)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		job.Name = name
		deduped = append(deduped, job)
		if len(deduped) >= 12 {
			return deduped
		}
	}
	return deduped
}

func schedulerInventoryContentIsSufficient(content string, ctx *GuardContext, jobs []schedulerInventoryJobEvidence) bool {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" || responseIsPureTaskDeferral(trimmed) {
		return false
	}
	lower := strings.ToLower(trimmed)
	if containsAnyMarker(lower, []string{
		"already checked earlier", "already retrieved earlier", "already inspected earlier",
		"let me examine", "let me inspect", "let me check", "i'll analyze", "i will analyze",
	}) && !contentMentionsSchedulerEvidence(trimmed, jobs) {
		return false
	}
	if !contentMentionsSchedulerEvidence(trimmed, jobs) {
		return false
	}
	lowerPrompt := ""
	if ctx != nil {
		lowerPrompt = strings.ToLower(ctx.UserPrompt)
	}
	if schedulerInventoryFollowupAsksComparison(lowerPrompt) && !containsAnyMarker(lower, []string{
		"redundant", "duplicate", "overlap", "different", "distinct", "same schedule",
		"consolidat", "keep", "merge",
	}) {
		return false
	}
	return true
}

func schedulerInventoryFollowupAsksComparison(lowerPrompt string) bool {
	return containsAnyMarker(lowerPrompt, []string{
		"different things", "redundant", "duplicates", "duplicate", "overlap",
		"each of them", "those jobs", "these jobs",
	})
}

func contentMentionsSchedulerEvidence(content string, jobs []schedulerInventoryJobEvidence) bool {
	lower := strings.ToLower(content)
	for _, job := range jobs {
		if strings.TrimSpace(job.Name) != "" && strings.Contains(lower, strings.ToLower(job.Name)) {
			return true
		}
	}
	return false
}

func formatSchedulerInventoryOutcome(jobs []schedulerInventoryJobEvidence) string {
	healthLike := make([]schedulerInventoryJobEvidence, 0, len(jobs))
	distinct := make([]schedulerInventoryJobEvidence, 0, len(jobs))
	for _, job := range jobs {
		lower := strings.ToLower(job.Name + " " + job.Task)
		if containsAnyMarker(lower, []string{"health", "check", "uptime", "memory", "disk", "service"}) {
			healthLike = append(healthLike, job)
		} else {
			distinct = append(distinct, job)
		}
	}

	var b strings.Builder
	if len(healthLike) >= 2 {
		b.WriteString("Based on the observed cron inventory, the jobs are partially redundant, not identical. ")
		b.WriteString("The health-check-like jobs ")
		b.WriteString(formatSchedulerJobList(healthLike, 5))
		b.WriteString(" overlap enough to be consolidation candidates")
		if shared := sharedSchedulerSchedules(healthLike); shared != "" {
			b.WriteString(" because they share schedule ")
			b.WriteString(shared)
		}
		b.WriteString(". ")
	} else {
		b.WriteString("Based on the observed cron inventory, I do not see enough duplicated health-check evidence to call the whole set redundant. ")
	}
	if len(distinct) > 0 {
		b.WriteString("The distinct jobs ")
		b.WriteString(formatSchedulerJobList(distinct, 6))
		b.WriteString(" should stay separate unless their task payloads are intentionally merged. ")
	}
	if len(healthLike) >= 2 {
		b.WriteString("Several health-check-like jobs share a schedule; compare their task payloads and consolidate to one comprehensive check if they do the same work, keeping the distinct jobs separate.")
	} else {
		b.WriteString("Closure action: compare the observed task payloads before deleting anything; same schedule alone is not proof of duplicate work.")
	}
	return b.String()
}

func formatSchedulerJobList(jobs []schedulerInventoryJobEvidence, limit int) string {
	if len(jobs) == 0 {
		return ""
	}
	if limit <= 0 || limit > len(jobs) {
		limit = len(jobs)
	}
	parts := make([]string, 0, limit)
	for _, job := range jobs[:limit] {
		parts = append(parts, "`"+job.Name+"`")
	}
	if len(jobs) > limit {
		parts = append(parts, fmt.Sprintf("%d more", len(jobs)-limit))
	}
	if len(parts) == 1 {
		return parts[0]
	}
	return strings.Join(parts[:len(parts)-1], ", ") + ", and " + parts[len(parts)-1]
}

func sharedSchedulerSchedules(jobs []schedulerInventoryJobEvidence) string {
	counts := map[string]int{}
	for _, job := range jobs {
		schedule := strings.TrimSpace(job.Schedule)
		if schedule == "" {
			continue
		}
		counts[schedule]++
	}
	var shared []string
	for schedule, count := range counts {
		if count >= 2 {
			shared = append(shared, schedule)
		}
	}
	if len(shared) == 0 {
		return ""
	}
	// Sort so the cited shared schedule is deterministic when several qualify
	// (map iteration order would otherwise vary the user-visible correction).
	sort.Strings(shared)
	return "`" + shared[0] + "`"
}

func inspectionListingOutcomeForGuardExhaustion(result ApplyResult, ctx *GuardContext) (string, bool) {
	if !result.RetryRequested || ctx == nil {
		return "", false
	}
	if strings.TrimSpace(result.RetryReason) != "omitted concrete inspection results from final answer" {
		return "", false
	}
	if countOnlyContractRe.MatchString(ctx.UserPrompt) || replyOnlyLiteral(ctx.UserPrompt) != "" {
		return "", false
	}
	entries := inspectionEvidenceEntries(ctx.ToolResults)
	if len(entries) == 0 {
		return "", false
	}
	return formatInspectionListingOutcome(entries, ctx), true
}

func formatInspectionListingOutcome(entries []string, ctx *GuardContext) string {
	target := "the inspected path"
	if len(ctx.InspectionRoots) > 0 && strings.TrimSpace(ctx.InspectionRoots[0]) != "" {
		target = ctx.InspectionRoots[0]
	}
	if len(entries) == 1 {
		return fmt.Sprintf("I observed `%s` in %s.", entries[0], target)
	}
	return fmt.Sprintf("I observed `%s` and `%s` in %s.", entries[0], entries[1], target)
}
