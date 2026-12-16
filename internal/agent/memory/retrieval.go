package memory

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog/log"

	"kopos/internal/core"
	"kopos/internal/db"
	"kopos/internal/db/vecstore"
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
	// Search selects the search candidate of the memory search bake-off. Empty is SearchDefault (C4).
	Search SearchCandidate
	// Settings are the operator's retrieval limits (memory.* keys), resolved to their defaults.
	Settings core.MemoryRetrievalSettings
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
		Settings:         core.DefaultMemoryRetrievalSettings(),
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
	charsPerToken int
	vectorIndex   *vecstore.Index // fast path of the vector leg; nil reads the row store

	// Async coalesced queue for recall-contact updates so interactive Retrieve calls never
	// block on the single SQLite writer lock (SetMaxOpenConns(1)) just to bump last_contacted_at.
	contactMu      sync.Mutex
	contactPending map[string]map[string]struct{}
	contactRunning bool
	contactDone    chan struct{}
}

// SetVectorIndex attaches the vector index the vector leg searches first (internal/db/vecstore).
// Without one, or when it fails, the leg reads the row store, which returns the same rows.
func (mr *Retriever) SetVectorIndex(ix *vecstore.Index) {
	mr.vectorIndex = ix
}

// SyncVectorIndex proactively copies newly stored embeddings into the attached DuckDB vector
// index in the background (e.g. after consolidation backfill) so the next interactive search
// does not pay the copy cost synchronously. No-op when no vector index is attached.
func (mr *Retriever) SyncVectorIndex(ctx context.Context) {
	if mr == nil || mr.vectorIndex == nil {
		return
	}
	if _, err := mr.vectorIndex.Sync(ctx); err != nil {
		log.Debug().Err(err).Msg("memory: background vector index sync failed (will retry on search)")
	}
}

// NewRetriever creates a retriever.
func NewRetriever(cfg RetrievalConfig, budgets TierBudget, store *db.Store) *Retriever {
	// Unset settings are the defaults, the same 0 = auto rule the memory.* keys follow.
	if cfg.Settings == (core.MemoryRetrievalSettings{}) {
		cfg.Settings = core.DefaultMemoryRetrievalSettings()
	}
	return &Retriever{
		config:        cfg,
		store:         store,
		budgets:       budgets,
		charsPerToken: cfg.Settings.CharsPerToken,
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

// (v1.0.6) SetIntents was removed — intents now travel via
// memory.WithIntents(ctx, ...) and are read by intentsFromContext(ctx)
// inside Retrieve. See intents_context.go for the rationale. Old callers
// that still used SetIntents will fail at compile time, which is the
// intended behavior: the shared-state pattern is gone, not renamed.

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
	ScoreSpread  float64 `json:"score_spread"`  // top-1 minus top-k score delta
	AvgFTSScore  float64 `json:"avg_fts_score"` // mean FTS leg score across results
	CorpusSize   int     `json:"corpus_size"`   // memory_index entries at query time
	HybridWeight float64 `json:"hybrid_weight"` // effective weight used (adaptive)

	// Scope constraints (E9). Filters and boosts are "kind:id" strings. ScopeBoostTouched counts rows whose score the boost multiplied.
	ScopeFilters      []string `json:"scope_filters,omitempty"`
	ScopeBoosts       []string `json:"scope_boosts,omitempty"`
	ScopeBoostTouched int      `json:"scope_boost_touched,omitempty"`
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
	ambientText := mr.retrieveAmbientRecent(ctx, mr.config.Settings.AmbientHours)
	assembled := AssembleContext(ctx, mr.store, sessionID, nil, workingText, ambientText)
	if assembled == nil {
		return ""
	}
	return assembled.Format()
}

// markContacted enqueues last_contacted_at bumps for the episodic/semantic memories surfaced by
// retrieval, so a recall resets their cold-demotion clock without blocking the interactive read
// path on the single SQLite writer lock. Concurrent calls coalesce into one short-lived background
// drain goroutine that exits as soon as the queue is empty.
func (mr *Retriever) markContacted(_ context.Context, evidence []Evidence) {
	if mr.store == nil || len(evidence) == 0 {
		return
	}
	mr.contactMu.Lock()
	enqueued := false
	for _, ev := range evidence {
		if ev.SourceID == "" {
			continue
		}
		if ev.SourceTable != "episodic_memory" && ev.SourceTable != "semantic_memory" {
			continue
		}
		if mr.contactPending == nil {
			mr.contactPending = make(map[string]map[string]struct{}, 2)
		}
		if mr.contactPending[ev.SourceTable] == nil {
			mr.contactPending[ev.SourceTable] = make(map[string]struct{})
		}
		mr.contactPending[ev.SourceTable][ev.SourceID] = struct{}{}
		enqueued = true
	}
	if !enqueued || mr.contactRunning {
		mr.contactMu.Unlock()
		return
	}
	mr.contactRunning = true
	done := make(chan struct{})
	mr.contactDone = done
	mr.contactMu.Unlock()

	go mr.drainContacted(done)
}

func (mr *Retriever) drainContacted(done chan struct{}) {
	defer close(done)
	repo := db.NewMemoryRepository(mr.store)
	for {
		mr.contactMu.Lock()
		if len(mr.contactPending) == 0 {
			mr.contactRunning = false
			mr.contactDone = nil
			mr.contactMu.Unlock()
			return
		}
		batch := mr.contactPending
		mr.contactPending = nil
		mr.contactMu.Unlock()

		writeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		for table, idSet := range batch {
			ids := make([]string, 0, len(idSet))
			for id := range idSet {
				ids = append(ids, id)
			}
			if err := repo.MarkContacted(writeCtx, table, ids); err != nil {
				if strings.Contains(err.Error(), "database is closed") {
					log.Debug().Err(err).Str("table", table).Int("count", len(ids)).
						Msg("memory: skipped recall contact write on closed store")
					continue
				}
				log.Warn().Err(err).Str("table", table).Int("count", len(ids)).
					Msg("memory: failed to record recall contact; cold-demotion clock not reset this turn")
			}
		}
		cancel()
	}
}

// WaitContacted blocks until any queued asynchronous recall-contact updates finish draining.
func (mr *Retriever) WaitContacted() {
	mr.contactMu.Lock()
	done := mr.contactDone
	mr.contactMu.Unlock()
	if done != nil {
		<-done
	}
}

// RetrieveWithMetrics fetches memories and returns both the injected text
// and observability metrics (Rust parity: retrieve_with_metrics).
func (mr *Retriever) RetrieveWithMetrics(ctx context.Context, sessionID, query string, totalTokens int) (string, RetrievalMetrics) {
	var metrics RetrievalMetrics
	if mr.store == nil {
		return "", metrics
	}

	// Record the scope constraints on the call.
	metrics.ScopeFilters = scopeLabels(ScopeFiltersFrom(ctx))
	metrics.ScopeBoosts = scopeLabels(scopeBoostsFrom(ctx))
	annotateScopeConstraints(ctx, metrics.ScopeFilters, metrics.ScopeBoosts)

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
	ctx = withQueryEmbedding(ctx, queryEmbed)
	ctx = withVectorMemo(ctx)
	if mr.config.Search.effective() == SearchQueryExpansion {
		ctx = mr.expandQuery(ctx, query)
	}
	if w, ok := ParseTimeWindow(query, time.Now()); ok {
		ctx = withTimeWindow(ctx, w)
		if tracer := retrievalTracerFromContext(ctx); tracer != nil {
			tracer.Annotate("retrieval.time_window", w)
		}
	}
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
	ambientText = mr.retrieveAmbientRecent(ctx, mr.config.Settings.AmbientHours)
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
	if sink := evidenceSinkFromContext(ctx); sink != nil {
		sink.Outside = outsideEvidence(filtered)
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
	mr.annotateRetrievalBand(ctx, metrics.RetrievalMode, totalTokens, result, filtered, workingText, ambientText)
	if totalCharsAllowed > 0 {
		metrics.BudgetUsedPct = float64(len(result)) / float64(totalCharsAllowed)
	}

	// Collapse detection.
	metrics.CorpusSize = corpusSize
	metrics.HybridWeight = AdaptiveHybridWeight(corpusSize)
	if len(filtered) >= 2 {
		metrics.ScoreSpread = filtered[0].Score - filtered[len(filtered)-1].Score
	}
	return result, metrics
}

// selectModeAndEmbedding picks the retrieval mode from session age and corpus
// size, then generates the query embedding when the mode and configured
// embedding client call for it.
func (mr *Retriever) selectModeAndEmbedding(ctx context.Context, sessionID, query string, corpusSize int) (RetrievalMode, []float32) {
	sessionAge := 10 * time.Minute // default for missing/unparseable sessions
	if mr.store != nil && sessionID != "" {
		// sessions.created_at is INTEGER epoch ms since migration 199. Parsing it as text
		// always failed, so every session silently fell back to the 10-minute default and the
		// retrieval mode never reflected a session's real age.
		var createdAtMs int64
		if err := mr.store.QueryRowContext(ctx,
			`SELECT created_at FROM sessions WHERE id = ?`, sessionID).Scan(&createdAtMs); err == nil {
			sessionAge = time.Since(db.TimeFromEpochMs(createdAtMs))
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
	var window *TimeWindow
	if w, ok := timeWindowFromContext(ctx); ok {
		window = &w
	}
	fused, fusionSummary := fuser.FuseIn(allEvidence, window)
	annotateFusionSummary(ctx, fusionSummary)
	fused, boostSummary := mr.applyScopeBoost(ctx, fused)
	annotateScopeBoost(ctx, boostSummary)

	llmReranker := NewLLMReranker(mr.config.LLMReranker, mr.completer)
	rerankCandidates := fused
	if reranked, ok := llmReranker.Rerank(ctx, query, fused); ok {
		rerankCandidates = reranked
	}
	reranker := NewReranker(mr.config.Reranker)
	maxEvidence := max(totalCharsAllowed/(mr.charsPerToken*mr.config.Settings.EvidenceTokens), mr.config.Settings.EvidenceMinItems)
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
