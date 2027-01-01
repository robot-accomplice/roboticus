package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

const toolNameForgetMemory = "forget_memory"

// MemoryForgetTool lets the operator purge mistaken, typo-corrupted, or unwanted memories
// from active recall. Authoritative rows in episodic_memory and semantic_memory are marked
// memory_state = 'superseded' (never hard-deleted), while their derived memory_index,
// embeddings, and memory_fts rows (plus matching session_messages embeddings when querying
// by text) are removed so semantic and full-text search stop resurfacing them.
type MemoryForgetTool struct {
	store *db.Store
}

// NewMemoryForgetTool constructs the operator-only memory forget/supersede tool.
func NewMemoryForgetTool(store *db.Store) *MemoryForgetTool {
	return &MemoryForgetTool{store: store}
}

func (t *MemoryForgetTool) Name() string { return toolNameForgetMemory }

func (t *MemoryForgetTool) Risk() RiskLevel { return RiskCaution }

func (t *MemoryForgetTool) Description() string {
	return "Supersede mistaken, outdated, or unwanted memories from active recall when explicitly instructed by the operator. Marks matching active episodic_memory and semantic_memory rows as superseded and removes their derived memory_index, embeddings, and memory_fts entries so search stops retrieving them. Requires either query (at least 3 characters) or explicit memory_ids, plus a brief reason. Use dry_run=true first if unsure how many records match."
}

func (t *MemoryForgetTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"query": {
				"type": "string",
				"description": "Case-insensitive substring to match against active episodic_memory, semantic_memory, and session_messages embeddings (minimum 3 characters). Required if memory_ids is omitted."
			},
			"memory_ids": {
				"type": "array",
				"items": { "type": "string" },
				"description": "Explicit episodic_memory or semantic_memory IDs to supersede directly. Required if query is omitted."
			},
			"reason": {
				"type": "string",
				"description": "Concise operator-stated reason for forgetting these records (recorded in state_reason and the audit log)."
			},
			"dry_run": {
				"type": "boolean",
				"description": "If true, preview matched records without modifying the database."
			},
			"max_matches": {
				"type": "integer",
				"description": "Maximum total records allowed to be superseded in one call (default 10, max 25). Refuses to mutate if more rows match."
			}
		},
		"required": ["reason"]
	}`)
}

type forgetMemoryParams struct {
	Query      string   `json:"query"`
	MemoryIDs  []string `json:"memory_ids"`
	Reason     string   `json:"reason"`
	DryRun     bool     `json:"dry_run"`
	MaxMatches int      `json:"max_matches"`
}

func (t *MemoryForgetTool) Execute(ctx context.Context, params string, tctx *Context) (*Result, error) {
	if tctx == nil || tctx.Authority < core.AuthorityOperator {
		return nil, fmt.Errorf("forbidden: only the operator can forget or supersede memories")
	}
	if t.store == nil {
		return nil, core.NewError(core.ErrDatabase, "store is not available")
	}
	var in forgetMemoryParams
	if err := json.Unmarshal([]byte(params), &in); err != nil {
		return nil, fmt.Errorf("invalid forget_memory parameters: %w", err)
	}
	in.Query = strings.TrimSpace(in.Query)
	in.Reason = strings.TrimSpace(in.Reason)
	if in.Reason == "" {
		return nil, fmt.Errorf("reason is required")
	}
	var cleanIDs []string
	seenID := make(map[string]bool, len(in.MemoryIDs))
	for _, raw := range in.MemoryIDs {
		id := strings.TrimSpace(raw)
		if id != "" && !seenID[id] {
			seenID[id] = true
			cleanIDs = append(cleanIDs, id)
		}
	}
	if in.Query == "" && len(cleanIDs) == 0 {
		return nil, fmt.Errorf("either query or memory_ids is required")
	}
	if in.Query != "" && utf8.RuneCountInString(in.Query) < core.MinForgetMemoryQueryRunes {
		return nil, fmt.Errorf("query must be at least %d characters", core.MinForgetMemoryQueryRunes)
	}
	maxMatches := in.MaxMatches
	if maxMatches <= 0 {
		maxMatches = core.DefaultForgetMemoryMaxMatches
	}
	if maxMatches > core.MaxForgetMemoryMatches {
		maxMatches = core.MaxForgetMemoryMatches
	}

	episodicMatches, semanticMatches, msgEmbeddingIDs, err := t.store.FindForgetMemoryMatches(ctx, in.Query, cleanIDs, maxMatches+1)
	if err != nil {
		return nil, err
	}
	totalMemoryRows := len(episodicMatches) + len(semanticMatches)
	totalMatched := totalMemoryRows + len(msgEmbeddingIDs)
	if totalMatched > maxMatches {
		return nil, fmt.Errorf("refusing to forget: %d active records matched (%d memories, %d message embeddings; exceeds max_matches=%d); narrow query or pass explicit memory_ids", totalMatched, totalMemoryRows, len(msgEmbeddingIDs), maxMatches)
	}

	allMatches := make([]db.ForgetMemoryMatch, 0, totalMemoryRows)
	allMatches = append(allMatches, episodicMatches...)
	allMatches = append(allMatches, semanticMatches...)

	if in.DryRun {
		out, _ := json.Marshal(map[string]any{
			"dry_run":                    true,
			"matched_memories":           len(allMatches),
			"matched_message_embeddings": len(msgEmbeddingIDs),
			"matches":                    allMatches,
		})
		return &Result{Output: string(out)}, nil
	}

	if totalMemoryRows == 0 && len(msgEmbeddingIDs) == 0 {
		out, _ := json.Marshal(map[string]any{
			"dry_run":             false,
			"episodic_superseded": 0,
			"semantic_superseded": 0,
			"index_removed":       0,
			"embeddings_removed":  0,
			"fts_removed":         0,
			"message":             "No active memories or embeddings matched.",
		})
		return &Result{Output: string(out)}, nil
	}

	counts, err := t.store.ApplyForgetMemorySupersession(ctx, in.Reason, episodicMatches, semanticMatches, msgEmbeddingIDs)
	if err != nil {
		return nil, err
	}

	log.Info().
		Str("reason", in.Reason).
		Str("query", in.Query).
		Int64("episodic_superseded", counts.EpisodicSuperseded).
		Int64("semantic_superseded", counts.SemanticSuperseded).
		Int64("index_removed", counts.IndexRemoved).
		Int64("embeddings_removed", counts.EmbeddingsRemoved).
		Int64("fts_removed", counts.FTSRemoved).
		Msg("forget_memory: operator superseded recall records")

	out, _ := json.Marshal(map[string]any{
		"dry_run":             false,
		"reason":              in.Reason,
		"episodic_superseded": counts.EpisodicSuperseded,
		"semantic_superseded": counts.SemanticSuperseded,
		"index_removed":       counts.IndexRemoved,
		"embeddings_removed":  counts.EmbeddingsRemoved,
		"fts_removed":         counts.FTSRemoved,
		"superseded":          allMatches,
	})
	return &Result{Output: string(out)}, nil
}
