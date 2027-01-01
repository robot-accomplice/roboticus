package pipeline

import (
	"context"
	"strings"

	agentmemory "roboticus/internal/agent/memory"
	"roboticus/internal/core"
	"roboticus/internal/db"
)

// ErrMemoryReviewNotPending is returned when an approve or reject decision targets a candidate
// that is no longer pending (already approved, rejected, or expired).
var ErrMemoryReviewNotPending = agentmemory.ErrReviewNotPending

// MemoryReviewCandidate is the transport-neutral view of a held memory candidate waiting for
// operator review (KOP-311 / dreaming plan F6).
type MemoryReviewCandidate struct {
	ID              string `json:"id"`
	Layer           string `json:"layer"`
	Origin          string `json:"origin"`
	Category        string `json:"category"`
	Key             string `json:"key"`
	Value           string `json:"value"`
	Provenance      string `json:"provenance"`
	UntrustedSource string `json:"untrusted_source"`
	Status          string `json:"status"`
	DecidedBy       string `json:"decided_by,omitempty"`
	DecisionReason  string `json:"decision_reason,omitempty"`
	DecidedAt       int64  `json:"decided_at,omitempty"`
	CreatedAt       int64  `json:"created_at"`
}

// ListMemoryReviewCandidates returns held memory review candidates matching status ("pending",
// "approved", "rejected", "expired", or "" / "all" for every status), oldest first.
func ListMemoryReviewCandidates(ctx context.Context, store *db.Store, status string) ([]MemoryReviewCandidate, error) {
	if store == nil {
		return nil, core.NewError(core.ErrDatabase, "memory store is not available")
	}
	s := strings.TrimSpace(strings.ToLower(status))
	if s == "all" {
		s = ""
	}
	list, err := agentmemory.NewManager(agentmemory.DefaultConfig(), store).ListReviewCandidates(ctx, s)
	if err != nil {
		return nil, err
	}
	out := make([]MemoryReviewCandidate, 0, len(list))
	for _, c := range list {
		out = append(out, MemoryReviewCandidate{
			ID:              c.ID,
			Layer:           c.Layer,
			Origin:          c.Origin,
			Category:        c.Category,
			Key:             c.Key,
			Value:           c.Value,
			Provenance:      string(c.Provenance),
			UntrustedSource: c.UntrustedSource,
			Status:          c.Status,
			DecidedBy:       c.DecidedBy,
			DecisionReason:  c.DecisionReason,
			DecidedAt:       c.DecidedAt,
			CreatedAt:       c.CreatedAt,
		})
	}
	return out, nil
}

// ApproveMemoryReviewCandidate promotes a pending held candidate into permanent memory and records
// the operator decision. Delegates to memory.Manager so CLI, dashboard, and API share one write path.
func ApproveMemoryReviewCandidate(ctx context.Context, store *db.Store, id, decidedBy string) error {
	if store == nil {
		return core.NewError(core.ErrDatabase, "memory store is not available")
	}
	return agentmemory.NewManager(agentmemory.DefaultConfig(), store).ApproveReviewCandidate(ctx, strings.TrimSpace(id), decidedBy)
}

// RejectMemoryReviewCandidate rejects a pending held candidate without writing it to memory.
func RejectMemoryReviewCandidate(ctx context.Context, store *db.Store, id, decidedBy, reason string) error {
	if store == nil {
		return core.NewError(core.ErrDatabase, "memory store is not available")
	}
	return agentmemory.NewManager(agentmemory.DefaultConfig(), store).RejectReviewCandidate(ctx, strings.TrimSpace(id), decidedBy, strings.TrimSpace(reason))
}
