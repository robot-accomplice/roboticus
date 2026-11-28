package pipeline

import (
	"context"

	agentmemory "kopos/internal/agent/memory"
	"kopos/internal/core"
	"kopos/internal/db"
	"kopos/internal/llm"
)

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
