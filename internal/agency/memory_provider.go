package agency

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/textutil"
	"roboticus/internal/vecmath"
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
	q        memorySource
	embedder agencyEmbedder
}

func NewMemoryProvider(q memorySource) *MemoryProvider {
	return &MemoryProvider{q: q}
}

// SetEmbedder injects (or clears) the semantic embedder used to rank proactive
// memory candidates against active unresolved questions (KOP-42).
func (p *MemoryProvider) SetEmbedder(embedder agencyEmbedder) {
	if p == nil {
		return
	}
	p.embedder = embedder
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
	entries = p.rankEntriesSemantically(ctx, entries)

	var candidates []CandidateAction
	for _, m := range entries {
		if isSelfReferentialAgencyNoise(m.Content) {
			continue
		}
		candidates = append(candidates, memoryCandidate(m.ID, m.SessionID, m.EntryType, m.Content, m.TaskID, m.Importance, m.CreatedAt))
	}

	return candidates, nil
}

// isSelfReferentialAgencyNoise filters out internal agency delegation prompts,
// deployment notices, and synthetic smoke-test strings so Duncan's own runtime
// bookkeeping never floods the proactive candidate queue.
func isSelfReferentialAgencyNoise(content string) bool {
	lower := strings.ToLower(strings.TrimSpace(content))
	if lower == "" {
		return true
	}
	for _, marker := range []string{
		"[delegated to agency]",
		"autonomous agency action approved by runtime policy",
		"deployment notice only",
		"[spoken via microphone; transcript above]",
		"smoke_nonexistent_",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// rankEntriesSemantically keeps unresolved questions first and orders remaining
// proactive memories by peak cosine similarity to those unresolved questions.
// When no embedder is wired or no unresolved questions exist, returns entries
// unchanged.
func (p *MemoryProvider) rankEntriesSemantically(ctx context.Context, entries []core.AgencyMemoryRow) []core.AgencyMemoryRow {
	if p.embedder == nil || len(entries) <= 1 {
		return entries
	}
	var anchors []core.AgencyMemoryRow
	var others []core.AgencyMemoryRow
	for _, e := range entries {
		if e.EntryType == "unresolved_question" {
			anchors = append(anchors, e)
		} else {
			others = append(others, e)
		}
	}
	if len(anchors) == 0 || len(others) <= 1 {
		return entries
	}
	var anchorVecs [][]float32
	for _, a := range anchors {
		if vec, err := p.embedder.Embed(ctx, strings.TrimSpace(a.Content)); err == nil && len(vec) > 0 {
			anchorVecs = append(anchorVecs, vec)
		}
	}
	if len(anchorVecs) == 0 {
		return entries
	}
	type scored struct {
		row core.AgencyMemoryRow
		sim float64
		idx int
	}
	ranked := make([]scored, len(others))
	for i, o := range others {
		best := -1.0
		if vec, err := p.embedder.Embed(ctx, strings.TrimSpace(o.Content)); err == nil && len(vec) > 0 {
			for _, av := range anchorVecs {
				if sim := vecmath.CosineSimilarity(av, vec); sim > best {
					best = sim
				}
			}
		}
		ranked[i] = scored{row: o, sim: best, idx: i}
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].sim != ranked[j].sim {
			return ranked[i].sim > ranked[j].sim
		}
		return ranked[i].idx < ranked[j].idx
	})
	out := make([]core.AgencyMemoryRow, 0, len(entries))
	out = append(out, anchors...)
	for _, r := range ranked {
		out = append(out, r.row)
	}
	return out
}

func memoryCandidate(id, sessionID, entryType, content, taskID string, importance int, createdAt string) CandidateAction {
	actionClass := "summarize"
	minimumLevel := core.AgencyLevelProactive
	summary := fmt.Sprintf("Summarize high-importance memory %q and identify any safe follow-up.", memoryPreview(content))
	if entryType == "unresolved_question" {
		actionClass = "diagnose"
		minimumLevel = core.AgencyLevelConservative
		// Hydrate the FULL question content and signal it is already provided, so the
		// model reasons about what is missing instead of trying to fetch the
		// DB-resident entry with filesystem tools — which leaks an inline
		// recall_memory call that never executes and drives the capability-denial /
		// task_deferral / internal_protocol guard storm (P1 RCA).
		summary = fmt.Sprintf("Inspect this unresolved question (full content already provided, no lookup needed): %q. Identify what additional evidence or user input is still required to resolve it.", strings.TrimSpace(content))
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
	return textutil.TruncateBytesWithSuffix(content, maxPreview, "...")
}
