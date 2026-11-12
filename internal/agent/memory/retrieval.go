package memory

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog/log"

	"kopos/internal/db"
	"kopos/internal/llm"
)

// RetrievalConfig controls hybrid RAG behavior.
type RetrievalConfig struct {
	HybridWeight     float64      // FTS vs embedding blend (0=FTS only, 1=embedding only, 0.5=balanced)
	EpisodicHalfLife float64      // Days for episodic decay (default 7)
	DecayFloor       float64      // Minimum decay factor (default 0.05)
	Fusion           FusionConfig // explicit fusion stage between retrieval and reranking
	LLMReranker      LLMRerankerConfig
	Reranker         RerankerConfig // reranker tuning parameters
}

// DefaultRetrievalConfig returns sensible defaults.
func DefaultRetrievalConfig() RetrievalConfig {
	return RetrievalConfig{
		HybridWeight:     0.5,
		EpisodicHalfLife: 7.0,
		DecayFloor:       0.05,
		Fusion:           DefaultFusionConfig(),
		LLMReranker:      DefaultLLMRerankerConfig(),
		Reranker:         DefaultRerankerConfig(),
	}
}

// Retriever coordinates retrieval across all memory stores.
//
// Concurrency contract: *Retriever is constructed once at daemon startup
// and shared across every concurrent request. No per-turn mutable state
// may live on this struct — per-call inputs (query, sessionID, budget,
// intent classification) must travel via function parameters or
// context.Context. Pre-v1.0.6 this struct carried an `intents` field
// that was set by a call-site helper before every Retrieve; under
// concurrent traffic turn A's SetIntents raced turn B's read in the
// routing logic. See intents_context.go for the ctx-value replacement
// (mirrors the RetrievalTracer pattern in retrieval_path.go).
type Retriever struct {
	config        RetrievalConfig
	store         *db.Store
	budgets       TierBudget
	embedClient   *llm.EmbeddingClient // shared client, set once at boot; self-rebinds on reprovision (see Manager.embedClient)
	completer     llm.Completer
	vectorIndex   db.VectorIndex
	charsPerToken int
}

// NewRetriever creates a retriever.
func NewRetriever(cfg RetrievalConfig, budgets TierBudget, store *db.Store) *Retriever {
	return &Retriever{
		config:        cfg,
		store:         store,
		budgets:       budgets,
		charsPerToken: 4,
	}
}

// SetEmbeddingClient attaches the shared embedding client for hybrid search.
// Called once during boot wiring; the client self-rebinds on reprovision.
func (mr *Retriever) SetEmbeddingClient(ec *llm.EmbeddingClient) {
	mr.embedClient = ec
}

// SetCompleter attaches an LLM completer for optional post-fusion reranking.
// The retriever remains fully functional without one; deterministic scoring is
// still the hard fallback path.
func (mr *Retriever) SetCompleter(c llm.Completer) {
	mr.completer = c
}

// SetVectorIndex attaches a vector index for ANN-based retrieval.
func (mr *Retriever) SetVectorIndex(idx db.VectorIndex) {
	mr.vectorIndex = idx
}

// (v1.0.6) SetIntents was removed — intents now travel via
// memory.WithIntents(ctx, ...) and are read by intentsFromContext(ctx)
// inside Retrieve. See intents_context.go for the rationale. Old callers
// that still used SetIntents will fail at compile time, which is the
// intended behavior: the shared-state pattern is gone, not renamed.

// MemoryEntry represents a memory result from ANN retrieval.
type MemoryEntry struct {
	SourceTable    string  `json:"source_table"`
	SourceID       string  `json:"source_id"`
	ContentPreview string  `json:"content_preview"`
	Similarity     float64 `json:"similarity"`
}

// RetrieveWithANN uses the vector index for approximate nearest-neighbor
// search over memory embeddings. Falls back to empty results if the index is
// not built or has insufficient entries.
func (mr *Retriever) RetrieveWithANN(ctx context.Context, embedding []float32, k int) []MemoryEntry {
	if mr.vectorIndex == nil || !mr.vectorIndex.IsBuilt() || k <= 0 {
		return nil
	}

	// Under a scope filter the index results are post-filtered (the index cannot filter itself);
	// a failed scope lookup returns nothing.
	results := db.ScopedVectorSearch(ctx, mr.store, mr.vectorIndex, embedding, k, ScopeFiltersFrom(ctx))
	entries := make([]MemoryEntry, len(results))
	for i, r := range results {
		entries[i] = MemoryEntry{
			SourceTable:    r.SourceTable,
			SourceID:       r.SourceID,
			ContentPreview: r.ContentPreview,
			Similarity:     r.Similarity,
		}
	}
	return entries
}

// Entry represents a retrieved memory.
type Entry struct {
	ID         string
	Tier       string
	EntryType  string
	Content    string
	Similarity float64
	AgeDays    float64
}

// RetrievalMetrics tracks observability data for memory retrieval (Rust parity).
type RetrievalMetrics struct {
	TotalEntries    int     `json:"total_entries"`
	MatchedEntries  int     `json:"matched_entries"`
	AvgSimilarity   float64 `json:"avg_similarity"`
	BudgetUsedPct   float64 `json:"budget_used_pct"`
	WorkingCount    int     `json:"working_count"`
	EpisodicCount   int     `json:"episodic_count"`
	SemanticCount   int     `json:"semantic_count"`
	ProceduralCount int     `json:"procedural_count"`
	RelationCount   int     `json:"relation_count"`
	AmbientCount    int     `json:"ambient_count"`
	RetrievalMode   string  `json:"retrieval_mode"`

	// Collapse detection signals — these track the health of retrieval precision.
	// ScoreSpread approaching 0 indicates semantic collapse (all results score alike).
	ScoreSpread    float64 `json:"score_spread"`     // top-1 minus top-k score delta
	AvgFTSScore    float64 `json:"avg_fts_score"`    // mean FTS leg score across results
	AvgVectorScore float64 `json:"avg_vector_score"` // mean vector leg score across results
	CorpusSize     int     `json:"corpus_size"`      // memory_index entries at query time
	HybridWeight   float64 `json:"hybrid_weight"`    // effective weight used (adaptive)

	// Scope constraints (E9). Filters and boosts are "kind:id" strings. ScopeFilterDropped counts
	// only candidates removed in Go (the vector post-filter); SQL-side removals are not countable
	// without a second query. ScopeBoostTouched counts rows whose score the boost multiplied.
	ScopeFilters       []string `json:"scope_filters,omitempty"`
	ScopeBoosts        []string `json:"scope_boosts,omitempty"`
	ScopeFilterDropped int      `json:"scope_filter_dropped,omitempty"`
	ScopeBoostTouched  int      `json:"scope_boost_touched,omitempty"`
}

// historyKeywords trigger inclusion of inactive/stale memories when present in query.
var historyKeywords = []string{
	"history", "historical", "previous", "earlier", "before",
	"past", "old", "resolved", "stale", "archive",
	"previously", "archived",
}

// Retrieve fetches relevant memories across all tiers within the total token budget.
func (mr *Retriever) Retrieve(ctx context.Context, sessionID, query string, totalTokens int) string {
	text, _ := mr.RetrieveWithMetrics(ctx, sessionID, query, totalTokens)
	return text
}

// RetrieveDirectOnly was removed in v1.0.6 (self-audit P2-L). It was
// the sole consumer of the daemon's fallback memory-assembly path
// (internal/daemon/daemon_adapters.go buildAgentContext), which was
// itself removed in v1.0.6 P1-B because the pipeline's Stage 8.5 is
// now the single authority for memory preparation. Leaving
// RetrieveDirectOnly as unused API surface would invite a future
// engineer to reintroduce the fallback pattern without realizing it's
// explicitly architecturally discouraged.
//
// If a future feature genuinely needs working+ambient-only memory
// without the full retrieval pipeline, the replacement is a new
// dedicated method with that specific purpose — NOT resurrecting this
// one under the same name.

// RetrieveActiveContext returns the direct-injected short-term context for a
// session without running semantic / episodic / procedural retrieval. This is
// the conversational working-memory frame: it should be available before the
// system decides whether a turn needs long-term enrichment.
func (mr *Retriever) RetrieveActiveContext(ctx context.Context, sessionID string, totalTokens int) string {
	if mr == nil || mr.store == nil {
		return ""
	}
	workingText := ""
	if budget := int(float64(totalTokens) * mr.budgets.Working); budget > 0 {
		workingText = mr.retrieveWorkingMemory(ctx, sessionID, "", budget)
	}
	ambientText := mr.retrieveAmbientRecent(ctx, 2)
	assembled := AssembleContext(ctx, mr.store, sessionID, nil, workingText, ambientText)
	if assembled == nil {
		return ""
	}
	return assembled.Format()
}

// markContacted bumps last_contacted_at for the episodic/semantic memories actually surfaced by
// retrieval, so a recall resets their cold-demotion clock — this is how memory earns its place by
// CONTACT (recall) rather than creation age (repairColdMemory). Only episodic_memory and
// semantic_memory carry the column; other tiers are skipped. Best-effort and logged, never fatal:
// a contact-bump failure must not fail the recall the caller is waiting on.
func (mr *Retriever) markContacted(ctx context.Context, evidence []Evidence) {
	if mr.store == nil || len(evidence) == 0 {
		return
	}
	byTable := map[string][]string{}
	for _, ev := range evidence {
		if ev.SourceID == "" {
			continue
		}
		switch ev.SourceTable {
		case "episodic_memory", "semantic_memory":
			byTable[ev.SourceTable] = append(byTable[ev.SourceTable], ev.SourceID)
		}
	}
	if len(byTable) == 0 {
		return
	}
	repo := db.NewMemoryRepository(mr.store)
	for table, ids := range byTable {
		if err := repo.MarkContacted(ctx, table, ids); err != nil {
			log.Warn().Err(err).Str("table", table).Int("count", len(ids)).
				Msg("memory: failed to record recall contact; cold-demotion clock not reset this turn")
		}
	}
}

// RetrieveWithMetrics fetches memories and returns both the injected text
// and observability metrics (Rust parity: retrieve_with_metrics).
func (mr *Retriever) RetrieveWithMetrics(ctx context.Context, sessionID, query string, totalTokens int) (string, RetrievalMetrics) {
	var metrics RetrievalMetrics
	if mr.store == nil {
		return "", metrics
	}

	// Record the scope constraints on the call, and count candidates the filter removes in Go.
	metrics.ScopeFilters = scopeLabels(ScopeFiltersFrom(ctx))
	metrics.ScopeBoosts = scopeLabels(scopeBoostsFrom(ctx))
	annotateScopeConstraints(ctx, metrics.ScopeFilters, metrics.ScopeBoosts)
	var drops *db.ScopeDropCounter
	if len(metrics.ScopeFilters) > 0 {
		ctx, drops = db.WithScopeDropCounter(ctx)
	}

	// Check if query requests historical/inactive memories.
	includeInactive := false
	if query != "" {
		lower := strings.ToLower(query)
		for _, kw := range historyKeywords {
			if strings.Contains(lower, kw) {
				includeInactive = true
				break
			}
		}
	}
	_ = includeInactive // Used in episodic/semantic retrieval below.

	// Select retrieval mode via strategy with real session age.
	corpusSize := mr.estimateCorpusSize(ctx)
	mode, queryEmbed := mr.selectModeAndEmbedding(ctx, sessionID, query, corpusSize)
	metrics.RetrievalMode = mode.String()

	totalCharsAllowed := totalTokens * mr.charsPerToken

	// ── Working state (direct injection, NOT searched) ──────────────
	// Working memory is active state, not a retrieval tier.
	var workingText, ambientText string
	if budget := int(float64(totalTokens) * mr.budgets.Working); budget > 0 {
		workingText = mr.retrieveWorkingMemory(ctx, sessionID, query, budget)
		if workingText != "" {
			metrics.WorkingCount = strings.Count(workingText, "\n- ") + 1
		}
	}
	ambientText = mr.retrieveAmbientRecent(ctx, 2)
	if ambientText != "" {
		metrics.AmbientCount = strings.Count(ambientText, "\n- ") + 1
	}

	// ── Agentic retrieval pipeline ──────────────────────────────────
	// 1. Decompose compound queries into subgoals.
	subgoals := Decompose(query)

	// 2. Route each subgoal to the appropriate memory tiers.
	router := NewRouter(corpusSize)
	allEvidence := mr.retrievePlannedEvidence(ctx, subgoals, router, intentsFromContext(ctx), totalTokens, queryEmbed, corpusSize)

	// 3.5–4. Fusion + rerank: centralize retrieval-quality scoring, then
	// discard weak evidence and protect against collapse.
	filtered, boostSummary := mr.fuseAndRerank(ctx, query, allEvidence, totalCharsAllowed)
	metrics.ScopeBoostTouched = boostSummary.Touched

	// Record recall contact: bump last_contacted_at for the memories actually surfaced, so
	// recalled memory resets its cold-demotion clock (it earns its place by contact, not age).
	mr.markContacted(ctx, filtered)

	// 5. Structured context assembly: evidence + gaps + contradictions.
	assembled := AssembleContext(ctx, mr.store, sessionID, filtered, workingText, ambientText)

	// Publish the typed evidence artifact to any caller that attached
	// an evidence sink to ctx. This lets the pipeline hand a
	// format-independent view of the same assembly state to the
	// verifier stage — no string parsing of rendered output. See
	// evidence_sink.go and v1.0.6 P2-C.
	if sink := evidenceSinkFromContext(ctx); sink != nil && assembled != nil {
		sink.Evidence = assembled.EvidenceArtifact
	}

	// ── Metrics ─────────────────────────────────────────────────────
	metrics.EpisodicCount = countByTier(filtered, TierEpisodic)
	metrics.SemanticCount = countByTier(filtered, TierSemantic)
	metrics.ProceduralCount = countByTier(filtered, TierProcedural)
	metrics.RelationCount = countByTier(filtered, TierRelationship)
	metrics.TotalEntries = metrics.WorkingCount + metrics.AmbientCount +
		metrics.EpisodicCount + metrics.SemanticCount +
		metrics.ProceduralCount + metrics.RelationCount
	metrics.MatchedEntries = metrics.TotalEntries

	result := assembled.Format()
	if totalCharsAllowed > 0 {
		metrics.BudgetUsedPct = float64(len(result)) / float64(totalCharsAllowed)
	}

	// Collapse detection.
	metrics.CorpusSize = corpusSize
	metrics.HybridWeight = AdaptiveHybridWeight(corpusSize)
	if len(filtered) >= 2 {
		metrics.ScoreSpread = filtered[0].Score - filtered[len(filtered)-1].Score
	}

	if drops != nil {
		metrics.ScopeFilterDropped = drops.Dropped()
		if tracer := retrievalTracerFromContext(ctx); tracer != nil {
			tracer.Annotate("retrieval.scope.filter_dropped", metrics.ScopeFilterDropped)
		}
	}
	return result, metrics
}

// selectModeAndEmbedding picks the retrieval mode from session age and corpus
// size, then generates the query embedding when the mode and configured
// embedding client call for it.
func (mr *Retriever) selectModeAndEmbedding(ctx context.Context, sessionID, query string, corpusSize int) (RetrievalMode, []float32) {
	sessionAge := 10 * time.Minute // default for missing/unparseable sessions
	if mr.store != nil && sessionID != "" {
		var createdAt string
		if err := mr.store.QueryRowContext(ctx,
			`SELECT created_at FROM sessions WHERE id = ?`, sessionID).Scan(&createdAt); err == nil {
			if t, err := time.Parse("2006-01-02 15:04:05", createdAt); err == nil {
				sessionAge = time.Since(t)
			}
		}
	}
	ec := mr.embedClient
	strategy := NewRetrievalStrategy(ec != nil, corpusSize)
	mode := strategy.SelectMode(query, sessionAge)

	// Generate query embedding if embedding client is available and mode uses it.
	var queryEmbed []float32
	if ec != nil && query != "" && mode != RetrievalKeyword && mode != RetrievalRecency {
		var err error
		queryEmbed, err = ec.EmbedSingle(ctx, query, llm.TaskSearchQuery)
		if err != nil {
			log.Warn().Err(err).Msg("failed to embed query, falling back to recency")
			// Rule-14: surface the degradation to recorded state so a later
			// "recall found nothing" is diagnosable as embed-failure -> recency-only,
			// not silently indistinguishable from an empty store.
			if tracer := retrievalTracerFromContext(ctx); tracer != nil {
				tracer.Annotate("retrieval.query_embed_failed", true)
				tracer.Annotate("retrieval.query_embed_error", err.Error())
			}
		}
	}
	return mode, queryEmbed
}

// fuseAndRerank centralizes route weight, provenance, freshness, authority, and
// corroboration into one retrieval-quality score, then applies LLM and
// heuristic reranking to discard weak evidence and protect against collapse.
func (mr *Retriever) fuseAndRerank(ctx context.Context, query string, allEvidence []Evidence, totalCharsAllowed int) ([]Evidence, ScopeBoostSummary) {
	fuser := NewFuser(mr.config.Fusion)
	fused, fusionSummary := fuser.Fuse(allEvidence)
	annotateFusionSummary(ctx, fusionSummary)
	fused, boostSummary := mr.applyScopeBoost(ctx, fused)
	annotateScopeBoost(ctx, boostSummary)

	llmReranker := NewLLMReranker(mr.config.LLMReranker, mr.completer)
	rerankCandidates := fused
	if reranked, ok := llmReranker.Rerank(ctx, query, fused); ok {
		rerankCandidates = reranked
	}
	reranker := NewReranker(mr.config.Reranker)
	maxEvidence := totalCharsAllowed / (mr.charsPerToken * 50) // rough estimate: ~50 tokens per evidence item
	if maxEvidence < 5 {
		maxEvidence = 5
	}
	return reranker.Filter(rerankCandidates, maxEvidence), boostSummary
}

type tierRetrievalJob struct {
	SubgoalIndex int
	TargetIndex  int
	Question     string
	Target       RetrievalTarget
	BudgetTokens int
}

type tierRetrievalResult struct {
	SubgoalIndex int
	TargetIndex  int
	Question     string
	Target       RetrievalTarget
	Evidence     []Evidence
}

func runTierRetrievalJobs(ctx context.Context, jobs []tierRetrievalJob, retrieve func(context.Context, tierRetrievalJob) []Evidence) []tierRetrievalResult {
	if len(jobs) == 0 {
		return nil
	}
	results := make([]tierRetrievalResult, len(jobs))
	var wg sync.WaitGroup
	for idx, job := range jobs {
		wg.Add(1)
		go func(slot int, j tierRetrievalJob) {
			defer wg.Done()
			results[slot] = tierRetrievalResult{
				SubgoalIndex: j.SubgoalIndex,
				TargetIndex:  j.TargetIndex,
				Question:     j.Question,
				Target:       j.Target,
				Evidence:     retrieve(ctx, j),
			}
		}(idx, job)
	}
	wg.Wait()
	sort.Slice(results, func(i, j int) bool {
		if results[i].SubgoalIndex != results[j].SubgoalIndex {
			return results[i].SubgoalIndex < results[j].SubgoalIndex
		}
		return results[i].TargetIndex < results[j].TargetIndex
	})
	return results
}
