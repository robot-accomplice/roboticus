package memory

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"kopos/internal/core"
	"kopos/internal/db"
	"kopos/internal/llm"
)

// ConsolidationEntry is a memory candidate for deduplication with a relevance score.
type ConsolidationEntry struct {
	ID       string
	Content  string
	Category string
	Score    float64
}

// Consolidator merges similar memory entries using Jaccard similarity.
type Consolidator struct {
	similarityThreshold float64
}

// NewConsolidator creates a Consolidator with the given similarity threshold (0-1).
func NewConsolidator(threshold float64) *Consolidator {
	return &Consolidator{similarityThreshold: threshold}
}

// Consolidate deduplicates entries by merging groups that are similar within
// the same category. The highest-scored entry in each group wins.
func (c *Consolidator) Consolidate(entries []ConsolidationEntry) []ConsolidationEntry {
	if len(entries) <= 1 {
		return entries
	}
	var merged []ConsolidationEntry
	used := make(map[int]bool)

	for i := range entries {
		if used[i] {
			continue
		}
		group := []ConsolidationEntry{entries[i]}
		for j := i + 1; j < len(entries); j++ {
			if used[j] {
				continue
			}
			if c.areSimilar(entries[i], entries[j]) {
				group = append(group, entries[j])
				used[j] = true
			}
		}
		merged = append(merged, c.mergeGroup(group))
		used[i] = true
	}
	return merged
}

func (c *Consolidator) areSimilar(a, b ConsolidationEntry) bool {
	if a.Category != b.Category {
		return false
	}
	return jaccardSimilarity(a.Content, b.Content) >= c.similarityThreshold
}

func (c *Consolidator) mergeGroup(group []ConsolidationEntry) ConsolidationEntry {
	if len(group) == 1 {
		return group[0]
	}
	best := group[0]
	for _, e := range group[1:] {
		if e.Score > best.Score {
			best.Content = e.Content
			best.Score = e.Score
		}
	}
	return best
}

// jaccardSimilarity computes word-level Jaccard similarity between two strings.
func jaccardSimilarity(a, b string) float64 {
	wordsA := strings.Fields(strings.ToLower(a))
	wordsB := strings.Fields(strings.ToLower(b))
	if len(wordsA) == 0 && len(wordsB) == 0 {
		return 1.0
	}
	setA := make(map[string]bool)
	for _, w := range wordsA {
		setA[w] = true
	}
	setB := make(map[string]bool)
	for _, w := range wordsB {
		setB[w] = true
	}
	intersection := 0
	for w := range setA {
		if setB[w] {
			intersection++
		}
	}
	union := len(setA) + len(setB) - intersection
	if union == 0 {
		return 0
	}
	return float64(intersection) / float64(union)
}

// ConsolidationReport holds per-phase counts from a memory curation run.
// The type name is retained for compatibility with existing call sites.
type ConsolidationReport struct {
	Indexed         int
	Deduped         int
	Repaired        int // rows the repair step corrected (consolidation_repair.go)
	Promoted        int
	Distilled       int
	ImagesDescribed int
	FactsExtracted  int
	// SourceFactsExtracted is how many facts source extraction took from outside-author tool results.
	SourceFactsExtracted int
	// ReviewsExpired is how many held candidates expired; ReviewsAnnounced how many the operator was told of.
	ReviewsExpired, ReviewsAnnounced int
	// IdeasGenerated is how many grounded proactive ideas the Phase 3 reflection pass recorded.
	IdeasGenerated     int
	EntitiesTyped      int
	EpisodesSummarized int
	// FactsDecided is how many facts the durability step decided (durable or decaying).
	FactsDecided int
	// LessonsCaptured is how many lessons the correction step wrote.
	LessonsCaptured    int
	RepliesRetired     int
	Superseded         int
	ConfidenceDecayed  int
	ImportanceDecayed  int
	Pruned             int
	Orphaned           int
	DerivableStale     int
	ObsidianScanned    int
	TierSynced         int
	SkillsConfSynced   int
	EmbeddingsBackfill int
	// Clustered is the number of knowledge-graph clusters formed by the clustering phase,
	// which rebuilds the topical grouping over the freshly-backfilled embeddings.
	Clustered int
	// ToolEfficacy is the number of use-case clusters whose observed tool record was promoted into
	// semantic memory, so a later turn can choose a tool from what has actually worked rather than
	// from the tool descriptions alone.
	ToolEfficacy int
	// ScopesCopied is the number of scope tags promotion copied onto new semantic rows.
	ScopesCopied int
	// ScopesSwept is the number of scope tags removed because their memory row no longer exists.
	ScopesSwept int
	// Phases records each step in run order: its input, what it changed, and why it changed
	// nothing when it changed nothing. Stored in consolidation_log.phases_json.
	Phases []PhaseOutcome
}

// ReindexReport records a focused memory_index rebuild.
type ReindexReport struct {
	Cleared       int64
	Indexed       int
	SkippedReason string
}

// LLMDistiller distills multiple episodic entries into a single semantic fact.
// This interface enables LLM-assisted episodic-to-semantic promotion during
// quiescent memory curation.
type LLMDistiller interface {
	Distill(ctx context.Context, entries []string) (string, error)
}

// ConsolidationPipeline runs the multi-phase memory curation lifecycle. The
// type name is retained for compatibility; Memory Consolidation is now the
// deduplication/promotion/distillation subset of this broader lifecycle.
type ConsolidationPipeline struct {
	// MinInterval prevents running more than once per this duration.
	MinInterval time.Duration
	// EmbedClient is used for backfilling embeddings on entries that were stored
	// before the embedding pipeline was connected. Nil disables backfill.
	EmbedClient *llm.EmbeddingClient
	// Distiller enables LLM-assisted episodic-to-semantic promotion.
	// When nil, falls back to longest-entry heuristic.
	Distiller LLMDistiller
	// MaxDistillPerRun limits the number of LLM distillation calls per memory
	// curation run for cost control. Default: 5.
	MaxDistillPerRun int
	// EmbeddingBackfillBatch caps how many active-but-unembedded rows PER TIER are
	// re-embedded per run. 0 uses defaultEmbeddingBackfillBatch. Config-driven (RCA
	// CC-3): a large dark corpus heals faster at a higher batch, bounded to protect a
	// slow local embedder.
	EmbeddingBackfillBatch int
	// Retention holds the confidence decay factor and floor (memory.retention), with
	// per-category overrides. nil = core.DefaultMemoryRetention().
	Retention *core.MemoryRetentionConfig
	// FactExtractor sends principal messages to the maintenance model for fact extraction
	// (consolidation_fact_extraction.go). nil disables the step; the run records why.
	FactExtractor FactExtractor
	// ImageDescriber describes the photos of principal messages before fact extraction reads
	// them (consolidation_image_description.go). Nil skips the step with a recorded reason.
	ImageDescriber ImageDescriber
	// PrincipalNames are the names of the principal (memory.principal_names): the entity step never
	// stores one as a contact.
	PrincipalNames []string
	// FactExtraction holds the resolved memory.fact_extraction settings.
	FactExtraction core.FactExtractionSettings
	// EpisodeSummary holds the resolved memory.episode_summary settings.
	EpisodeSummary core.EpisodeSummarySettings
	// FactDurability holds the resolved memory.fact_durability settings.
	FactDurability core.FactDurabilitySettings
	// CorrectionCapture holds the resolved memory.correction_capture settings.
	CorrectionCapture core.CorrectionCaptureSettings
	// PrincipalScope says whether a session scope key resolves to operator authority under the
	// pipeline's own rules. The durability step uses it for messages stored before message authority
	// was recorded. nil leaves those facts undecided.
	PrincipalScope func(scopeKey string) bool
	// TurnBusy reports whether a turn is in flight. Steps that call a model stop, and cancel a
	// running request, when it returns true. nil means no turn is ever in flight (tests, CLI).
	TurnBusy func() bool
	// SourceExtraction holds the resolved memory.source_extraction settings.
	SourceExtraction core.SourceExtractionSettings
	// Inspiration holds the resolved memory.inspiration settings.
	Inspiration core.InspirationSettings
	// OutsideSource reports whether a tool returns text that an outside author wrote: the turn taint
	// classification (tools.TaintsTurn), passed in because this package cannot import tools. nil skips
	// source extraction with a recorded reason.
	OutsideSource func(toolName string) bool
	// ReviewExpiry is how long a held candidate waits for a decision (memory.review.expiry_hours).
	// 0 = core.DefaultMemoryReviewExpiryHours.
	ReviewExpiry time.Duration
	// ReviewNotice sends one notice to the operator. nil leaves new candidates unannounced, with a
	// recorded reason, until a run that has it.
	ReviewNotice func(ctx context.Context, text string) error
	// SyncVectorIndex proactively copies newly backfilled embeddings into the vector index in the
	// background so the next interactive turn does not pay the copy cost synchronously.
	SyncVectorIndex func(ctx context.Context)
}

// defaultEmbeddingBackfillBatch is the per-tier embedding backfill cap when the
// config leaves EmbeddingBackfillBatch at 0. Matches the historical hardcoded LIMIT.
const defaultEmbeddingBackfillBatch = 25

// NewConsolidationPipeline creates a memory curation pipeline with a default
// 1-hour minimum interval. The function name is retained for compatibility.
func NewConsolidationPipeline() *ConsolidationPipeline {
	return &ConsolidationPipeline{
		MinInterval: time.Hour,
	}
}

// Run executes memory curation and returns a report.
// Phase order:
//   - Phase 0: Mark derivable tool outputs stale
//   - Phase 1: Index backfill
//   - Phase 2: Embedding backfill + Obsidian vault scan
//   - Phase 3: Memory consolidation (dedup, promotion, distillation)
//   - Phase 4: Memory governance (supersession, tier/skill sync)
//   - Phase 5: Confidence + importance decay
//   - Phase 6: Pruning + orphan cleanup
func (p *ConsolidationPipeline) Run(ctx context.Context, store *db.Store) ConsolidationReport {
	var report ConsolidationReport

	// Gate: check last curation time.
	if !p.shouldRun(ctx, store) {
		log.Debug().Msg("memory curation: skipped (ran recently)")
		return report
	}

	// Curation mutates memory and derived memory surfaces. Do not run any phase
	// while a session is active; force bypasses interval gating only, not
	// quiescence safety.
	if !isQuiescent(ctx, store) {
		log.Debug().Msg("memory curation: skipped (session active within 5s)")
		return report
	}

	// Each step is recorded with its input and, when it changes nothing, the reason
	// (consolidation_phase_outcome.go says why).
	ctx, notes := withPhaseNotes(ctx)
	step := func(name string, changed int) int {
		report.Phases = append(report.Phases, notes.outcome(name, changed))
		return changed
	}

	report.DerivableStale = step("derivable_stale", p.Phase0_MarkDerivableStale(ctx, store))
	// Fact extraction runs before indexing and embedding, so the facts it writes are searchable by
	// both legs when this run ends.
	report.ImagesDescribed = step(phaseImageDescriptionName, p.phaseImageDescription(ctx, store))
	report.FactsExtracted = step(phaseFactExtractionName, p.phaseFactExtraction(ctx, store))
	// Before entity typing and durability, so a source fact is typed and decided in the same run.
	report.SourceFactsExtracted = step(phaseSourceExtractionName, p.phaseSourceExtraction(ctx, store))
	report.EntitiesTyped = step(phaseEntitiesName, p.phaseEntities(ctx, store))
	// After entity typing: supersession looks first at durable facts that share an entity.
	report.FactsDecided = step(phaseFactDurabilityName, p.phaseFactDurability(ctx, store))
	report.LessonsCaptured = step(phaseCorrectionCaptureName, p.phaseCorrectionCapture(ctx, store))
	report.EpisodesSummarized = step(phaseEpisodeSummaryName, p.phaseEpisodeSummaries(ctx, store))
	report.RepliesRetired = step(phaseRetireRepliesName, p.phaseRetireReplies(ctx, store))
	report.Indexed = step("index_backfill", p.phaseIndexBackfill(ctx, store))
	report.EmbeddingsBackfill = step("embedding_backfill", p.phaseEmbeddingBackfill(ctx, store))
	// Rebuild knowledge-graph clusters after the embeddings are current, so cluster-aware
	// recall + the dashboard cluster view reflect the latest memory (kg-clusters slice 3).
	report.Clustered = step("clustering", p.phaseClustering(ctx, store))
	report.ObsidianScanned = step("obsidian_scan", p.Phase2_ObsidianVaultScan(ctx, store))
	report.Repaired = step(phaseRepairName, p.phaseRepair(ctx, store))
	report.Deduped = step("within_tier_dedup", p.phaseWithinTierDedup(ctx, store))
	promoted, scopesCopied := p.episodicPromotion(ctx, store)
	report.Promoted, report.ScopesCopied = step(phaseEpisodicPromotionName, promoted), scopesCopied
	report.Distilled = step(phaseEpisodeDistillationName, p.phaseEpisodeDistillation(ctx, store))
	// Runs after the episode distillation and on the same active-episode window: the two read the
	// same rows for different facts, this one for the per-tool record the other flattens away.
	report.ToolEfficacy = step("tool_efficacy", p.phaseToolEfficacyDistillation(ctx, store))
	report.Superseded = step("contradiction_detection", p.phaseContradictionDetection(ctx, store))
	report.ConfidenceDecayed = step("confidence_decay", p.phaseConfidenceDecay(ctx, store))
	report.TierSynced = step("tier_sync", p.Phase4_TierStateSync(ctx, store))
	report.SkillsConfSynced = step("skills_confidence_sync", p.phaseSkillsConfidenceSync(ctx, store))
	report.ImportanceDecayed = step("importance_decay", p.phaseImportanceDecay(ctx, store))
	report.Pruned = step("pruning", p.phasePruning(ctx, store))
	orphaned, scopesSwept := p.orphanCleanup(ctx, store)
	report.Orphaned, report.ScopesSwept = step("orphan_cleanup", orphaned), scopesSwept
	expired, announced := p.phaseReviewQueue(ctx, store)
	report.ReviewsExpired, report.ReviewsAnnounced = step(phaseReviewQueueName, expired), announced
	report.IdeasGenerated = step(phaseInspirationName, p.phaseInspirationReflection(ctx, store))
	_ = step(phaseAgencyRulesName, p.phaseAgencyRuleExtraction(ctx, store))

	// Record the run.
	p.recordRun(ctx, store, report)

	log.Info().
		Int("derivable_stale", report.DerivableStale).
		Int("indexed", report.Indexed).
		Int("embeddings_backfill", report.EmbeddingsBackfill).
		Int("clustered", report.Clustered).
		Int("deduped", report.Deduped).
		Int("repaired", report.Repaired).
		Int("obsidian_scanned", report.ObsidianScanned).
		Int("promoted", report.Promoted).
		Int("superseded", report.Superseded).
		Int("confidence_decayed", report.ConfidenceDecayed).
		Int("tier_synced", report.TierSynced).
		Int("skills_conf_synced", report.SkillsConfSynced).
		Int("importance_decayed", report.ImportanceDecayed).
		Int("pruned", report.Pruned).
		Int("orphaned", report.Orphaned).
		Int("scopes_copied", report.ScopesCopied).
		Int("scopes_swept", report.ScopesSwept).
		Msg("memory curation: complete")

	return report
}

// ReindexMemorySearchIndex rebuilds memory_index without running the full
// curation lifecycle. It is the central seam for CLI/mechanic repair callers
// that need search-index hygiene without deduplication, pruning, or promotion.
func ReindexMemorySearchIndex(ctx context.Context, store *db.Store) (ReindexReport, error) {
	var report ReindexReport
	if store == nil {
		report.SkippedReason = "store_unavailable"
		return report, nil
	}
	if !isQuiescent(ctx, store) {
		report.SkippedReason = "sessions_recently_active"
		return report, nil
	}
	res, err := store.ExecContext(ctx, `DELETE FROM memory_index`)
	if err != nil {
		return report, err
	}
	if cleared, err := res.RowsAffected(); err == nil {
		report.Cleared = cleared
	}
	report.Indexed = NewConsolidationPipeline().phaseIndexBackfill(ctx, store)
	return report, nil
}

// isQuiescent returns true if no sessions have been active in the last 5 seconds.
//
// The cutoff is epoch ms, because sessions.updated_at is INTEGER (KOP-434). SQLite sorts every
// INTEGER before every TEXT, so comparing the column against a datetime() string is never true
// and the gate would report quiescence while a turn is running.
func isQuiescent(ctx context.Context, store *db.Store) bool {
	var active int64
	err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sessions
		 WHERE status = 'active'
		   AND updated_at > CAST(unixepoch('now', '-5 seconds') AS INTEGER) * 1000`).Scan(&active)
	if err != nil {
		return false // default to non-quiescent on error (Rust: unwrap_or(1))
	}
	return active == 0
}

// shouldRun checks if enough time has passed since the last consolidation.
func (p *ConsolidationPipeline) shouldRun(ctx context.Context, store *db.Store) bool {
	var lastRun sql.NullString
	err := store.QueryRowContext(ctx,
		`SELECT MAX(created_at) FROM consolidation_log`).Scan(&lastRun)
	if err != nil || !lastRun.Valid {
		return true
	}
	t, err := time.Parse("2006-01-02 15:04:05", lastRun.String)
	if err != nil {
		return true
	}
	return time.Since(t) >= p.MinInterval
}

// recordRun persists the consolidation report.
func (p *ConsolidationPipeline) recordRun(ctx context.Context, store *db.Store, r ConsolidationReport) {
	phases, _ := json.Marshal(r.Phases) // a slice of plain structs always marshals
	_, err := store.ExecContext(ctx,
		`INSERT INTO consolidation_log (id, indexed, deduped, promoted, confidence_decayed, importance_decayed, pruned, orphaned, phases_json)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		db.NewID(), r.Indexed, r.Deduped, r.Promoted, r.ConfidenceDecayed, r.ImportanceDecayed, r.Pruned, r.Orphaned, string(phases))
	if err != nil {
		log.Warn().Err(err).Msg("consolidation: failed to record run")
	}
}
