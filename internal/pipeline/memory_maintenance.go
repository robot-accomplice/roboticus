package pipeline

import (
	"context"
	"strings"

	agentmemory "kopos/internal/agent/memory"
	"kopos/internal/core"
	"kopos/internal/db"
	"kopos/internal/llm"
)

// MemoryMaintenanceReport captures the outcome of operator-triggered memory
// maintenance.
type MemoryMaintenanceReport struct {
	// Consolidation keeps the legacy JSON shape for compatibility. The
	// operator-facing operation is Memory Curation.
	Consolidation agentmemory.ConsolidationReport `json:"consolidation"`
	IndexBuilt    bool                            `json:"index_built"`
	EntryCount    int                             `json:"entry_count"`
	VectorIndex   db.VectorIndex                  `json:"-"` // built index for caller to attach to Retriever/Manager
}

// ConsolidationOpts configures optional memory curation dependencies.
type ConsolidationOpts struct {
	EmbedClient *llm.EmbeddingClient
	LLMService  *llm.Service
	// EmbeddingBackfillBatch is the config-driven per-tier embedding backfill cap
	// (0 = the pipeline default). Threaded to ConsolidationPipeline (RCA CC-3).
	EmbeddingBackfillBatch int
	// Retention is the memory.retention config (confidence decay). nil = the built-in defaults.
	Retention *core.MemoryRetentionConfig
}

// RunMemoryConsolidation executes production Memory Curation from the canonical
// pipeline layer so API connectors stay thin. The name is retained as a
// compatibility alias for the legacy command/API path.
func RunMemoryConsolidation(ctx context.Context, store *db.Store, force bool, opts ...ConsolidationOpts) agentmemory.ConsolidationReport {
	// Background maintenance writer: yields the serialized writer to startup and the
	// inference path so consolidation can never stall a turn (per-subsystem fairness).
	ctx = core.WithDBWriter(ctx, core.DBWriterMemoryConsolidation)
	pipe := agentmemory.NewConsolidationPipeline()
	if force {
		pipe.MinInterval = 0
	}
	if len(opts) > 0 {
		o := opts[0]
		if o.EmbedClient != nil {
			pipe.EmbedClient = o.EmbedClient
		}
		if o.LLMService != nil {
			pipe.Distiller = &agentmemory.ServiceDistiller{LLMSvc: o.LLMService}
		}
		pipe.EmbeddingBackfillBatch = o.EmbeddingBackfillBatch
		pipe.Retention = o.Retention
	}
	return pipe.Run(ctx, store)
}

// VectorIndexThreshold is the corpus size at which partitions use HNSW
// instead of brute-force. Matches the adaptive weight inflection point.
const VectorIndexThreshold = 1000

// RebuildMemoryIndex rebuilds the ANN index from persisted embeddings.
// Uses a PartitionedIndex that routes entries to hot (working + episodic)
// and warm (semantic + procedural + relationship) partitions. Each partition
// gets an HNSW graph when the total corpus exceeds the threshold.
func RebuildMemoryIndex(ctx context.Context, store *db.Store) (MemoryMaintenanceReport, error) {
	if err := ensureEmbeddingJSONColumn(ctx, store); err != nil {
		return MemoryMaintenanceReport{}, err
	}

	idx := db.NewPartitionedIndex(VectorIndexThreshold)
	if err := idx.BuildFromStore(store); err != nil {
		return MemoryMaintenanceReport{}, err
	}

	return MemoryMaintenanceReport{
		IndexBuilt:  idx.IsBuilt(),
		EntryCount:  idx.EntryCount(),
		VectorIndex: idx,
	}, nil
}

func ensureEmbeddingJSONColumn(ctx context.Context, store *db.Store) error {
	_, err := store.ExecContext(ctx, `ALTER TABLE embeddings ADD COLUMN embedding_json TEXT`)
	if err == nil {
		return nil
	}
	lower := strings.ToLower(err.Error())
	if strings.Contains(lower, "duplicate column") || strings.Contains(lower, "duplicate column name") {
		return nil
	}
	return err
}
