package agency

import (
	"context"
	"fmt"
	"strings"

	"roboticus/internal/core"
)

// memorySource is the narrow, consumer-declared port the memory provider depends
// on: it receives typed rows, never *sql.Rows or raw SQL.
type memorySource interface {
	ProactiveMemory(ctx context.Context) ([]core.AgencyMemoryRow, error)
}

// MemoryProvider turns durable executive and high-importance memory state into
// safe proactive candidates. It observes memory only; execution remains
// policy-gated and pipeline-owned.
type MemoryProvider struct {
	q memorySource
}

func NewMemoryProvider(q memorySource) *MemoryProvider {
	return &MemoryProvider{q: q}
}

func (p *MemoryProvider) ProviderName() string {
	return "memory"
}

func (p *MemoryProvider) Candidates(ctx context.Context, cfg core.AgencyConfig) ([]CandidateAction, error) {
	if p == nil || p.q == nil || !contains(cfg.AllowedScopes, "memory") {
		return nil, nil
	}

	entries, err := p.q.ProactiveMemory(ctx)
	if err != nil {
		return nil, err
	}

	var candidates []CandidateAction
	for _, m := range entries {
		candidates = append(candidates, memoryCandidate(m.ID, m.SessionID, m.EntryType, m.Content, m.TaskID, m.Importance, m.CreatedAt))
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
