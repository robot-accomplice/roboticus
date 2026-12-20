// Code organization: part of package llm, split from service.go (~500-line cap).

package llm

import (
	"context"
	"fmt"
	"strings"

	"kopos/internal/errbus"
)

type CostMetadata struct {
	TurnID    string
	Latency   int64   // milliseconds
	Quality   float64 // 0–1
	Escalated bool
	Cached    bool
	Tier      string // routing tier (e.g., "local", "cloud", "premium")
}

// recordCost logs inference cost to the database for analytics.
// Populates all Rust-parity fields: model, provider, tokens, cost,
// latency_ms, quality_score, escalation, turn_id, cached.
func (s *Service) recordCost(ctx context.Context, providerName string, resp *Response) {
	s.recordCostWithMeta(ctx, providerName, resp, CostMetadata{})
}

// recordCostWithMeta logs inference cost with full metadata (Rust parity).
func (s *Service) recordCostWithMeta(ctx context.Context, providerName string, resp *Response, meta CostMetadata) {
	if s.store == nil {
		return
	}

	client, ok := s.providers[providerName]
	if !ok {
		return
	}

	cost := resp.Usage.Cost(client.provider)
	escalated := 0
	if meta.Escalated {
		escalated = 1
	}
	cached := 0
	if meta.Cached {
		cached = 1
	}
	// Determine tier from provider metadata if not explicitly set.
	tier := meta.Tier
	if tier == "" && client.provider.IsLocal {
		tier = "local"
	} else if tier == "" {
		tier = "cloud"
	}

	// Normalize model name to always include provider prefix for consistent grouping.
	// Prevents duplicates like "qwen3.5:35b" vs "ollama/qwen3.5:35b" in analytics.
	modelName := resp.Model
	if providerName != "" && !strings.Contains(modelName, "/") {
		modelName = providerName + "/" + modelName
	}

	source, jobID := CostSourceFromContext(ctx)
	var jobIDArg any
	if jobID != "" {
		jobIDArg = jobID
	}

	// Keep the ceiling's memo current: a burst inside one TTL window must not all see the
	// same pre-burst total and each pass a budget the first call already exhausted.
	s.noteSpend(cost)
	s.noteBackgroundSpend(source, cost)
	s.noteAgencyCloudSpend(source, client.provider.IsLocal, int64(resp.Usage.InputTokens+resp.Usage.OutputTokens), cost)

	_, err := s.store.ExecContext(ctx,
		`INSERT INTO inference_costs (id, model, provider, tokens_in, tokens_out, cost,
		 tier, latency_ms, quality_score, escalation, turn_id, cached, source, job_id,
		 cache_creation_tokens, cache_read_tokens, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, datetime('now'))`,
		fmt.Sprintf("%s-%s-%d", resp.ID, modelName, resp.Usage.OutputTokens),
		modelName, providerName,
		resp.Usage.InputTokens, resp.Usage.OutputTokens, cost,
		tier, meta.Latency, meta.Quality, escalated, meta.TurnID, cached, source, jobIDArg,
		resp.Usage.CacheCreationTokens, resp.Usage.CacheReadTokens,
	)
	if err != nil {
		s.errBus.ReportEvent(errbus.ErrorEvent{
			Subsystem: "llm",
			Op:        "record_cost",
			Err:       err,
			Severity:  errbus.SevWarning,
			Model:     resp.Model,
			Metadata:  map[string]string{"provider": providerName, "turn_id": meta.TurnID},
		})
	}
}

func contains(slice []string, s string) bool {
	for _, v := range slice {
		if v == s {
			return true
		}
	}
	return false
}
