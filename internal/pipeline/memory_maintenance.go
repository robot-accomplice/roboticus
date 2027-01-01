package pipeline

import (
	"context"

	agentmemory "roboticus/internal/agent/memory"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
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
	// FactExtraction is the memory.fact_extraction config. The zero value is the defaults.
	FactExtraction core.MemoryFactExtractionConfig
	// EpisodeSummary is the memory.episode_summary config. The zero value is the defaults.
	EpisodeSummary core.MemoryEpisodeSummaryConfig
	// FactDurability is the memory.fact_durability config. The zero value is the defaults.
	FactDurability core.MemoryFactDurabilityConfig
	// CorrectionCapture is the memory.correction_capture config. The zero value is the defaults.
	CorrectionCapture core.MemoryCorrectionCaptureConfig
	// PrincipalNames is memory.principal_names.
	PrincipalNames []string
	// PrincipalScope resolves a session scope key to operator authority (see
	// ConsolidationPipeline.PrincipalScope). nil leaves facts of older messages undecided.
	PrincipalScope func(scopeKey string) bool
	// SourceExtraction is the memory.source_extraction config. The zero value is the defaults.
	SourceExtraction core.MemorySourceExtractionConfig
	// Inspiration is the memory.inspiration config. The zero value is the defaults.
	Inspiration core.MemoryInspirationConfig
	// Review is the memory.review config.
	Review core.MemoryReviewConfig
	// Curation is the memory.curation config. The zero value is the defaults (#35).
	Curation core.MemoryCurationConfig
	// ReviewNotice sends one notice to the operator. nil leaves new review candidates unannounced.
	ReviewNotice func(ctx context.Context, text string) error
	// SyncVectorIndex proactively syncs newly backfilled embeddings into the vector index.
	SyncVectorIndex func(ctx context.Context)
}

// RunMemoryConsolidation executes production Memory Curation from the canonical
// pipeline layer so API connectors stay thin. The name is retained as a
// compatibility alias for the legacy command/API path.
func RunMemoryConsolidation(ctx context.Context, store *db.Store, force bool, opts ...ConsolidationOpts) agentmemory.ConsolidationReport {
	// Background maintenance writer: yields the serialized writer to startup and the
	// inference path so consolidation can never stall a turn (per-subsystem fairness).
	ctx = core.WithDBWriter(ctx, core.DBWriterMemoryConsolidation)
	pipe := agentmemory.NewConsolidationPipeline()
	// Steps that call a model yield to turns and active model-exercise benchmarks: on a
	// single-slot local server they would otherwise take the slot between timed calls (#222).
	pipe.TurnBusy = func() bool {
		return TurnsInFlight() > 0 || db.HasRunningBenchmark(ctx, store, db.DefaultBenchmarkStaleAfter)
	}
	pipe.FactExtraction = core.MemoryFactExtractionConfig{}.Settings()
	pipe.EpisodeSummary = core.MemoryEpisodeSummaryConfig{}.Settings()
	pipe.FactDurability = core.MemoryFactDurabilityConfig{}.Settings()
	pipe.CorrectionCapture = core.MemoryCorrectionCaptureConfig{}.Settings()
	pipe.SourceExtraction = core.MemorySourceExtractionConfig{}.Settings()
	pipe.Inspiration = core.MemoryInspirationConfig{}.Settings()
	pipe.Curation = core.MemoryCurationConfig{}.Settings()
	if force {
		pipe.MinInterval = 0
	}
	if len(opts) > 0 {
		o := opts[0]
		if o.EmbedClient != nil {
			pipe.EmbedClient = o.EmbedClient
		}
		if o.LLMService != nil {
			pipe.Distiller = &agentmemory.ServiceDistiller{
				LLMSvc:        o.LLMService,
				MaxEventChars: o.Curation.Settings().MaxDistillEventChars,
			}
			pipe.FactExtractor = &agentmemory.ServiceFactExtractor{LLMSvc: o.LLMService}
			pipe.ImageDescriber = &agentmemory.ServiceImageDescriber{LLMSvc: o.LLMService}
		}
		pipe.EmbeddingBackfillBatch = o.EmbeddingBackfillBatch
		pipe.Retention = o.Retention
		pipe.FactExtraction = o.FactExtraction.Settings()
		pipe.EpisodeSummary = o.EpisodeSummary.Settings()
		pipe.PrincipalNames = o.PrincipalNames
		pipe.FactDurability = o.FactDurability.Settings()
		pipe.CorrectionCapture = o.CorrectionCapture.Settings()
		pipe.PrincipalScope = o.PrincipalScope
		pipe.SourceExtraction = o.SourceExtraction.Settings()
		pipe.Inspiration = o.Inspiration.Settings()
		pipe.Curation = o.Curation.Settings()
		if !force {
			pipe.MinInterval = pipe.Curation.MinInterval
		}
		pipe.ReviewExpiry = o.Review.Expiry()
		pipe.ReviewNotice = o.ReviewNotice
		pipe.SyncVectorIndex = o.SyncVectorIndex
	}
	// The turn taint's classification, for every caller (daemon heartbeat and API): one list of
	// outside-author tools decides both what limits a turn and what source extraction reads.
	pipe.OutsideSource = agenttools.TaintsTurn
	return pipe.Run(ctx, store)
}
