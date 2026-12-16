package core

import (
	"fmt"
	"time"
)

// SittingGap is the pause that ends a sitting. Within a sitting the operator refers back freely
// ("send it", "there are errors in it"), so its history reaches the model verbatim; only an
// earlier sitting is split by topic and summarized. Memory curation uses the same sitting as the
// context of an episode summary. Measured on the local instance (2026-12-07): pauses inside one
// conversation reached 33 minutes, while dormant sessions paused for hours.
const SittingGap = time.Hour

// defaultMemoryConfig returns the default MemoryConfig sub-struct.
func defaultMemoryConfig() MemoryConfig {
	return MemoryConfig{
		WorkingBudget:        30,
		EpisodicBudget:       25,
		SemanticBudget:       20,
		ProceduralBudget:     15,
		RelationshipBudget:   10,
		HybridWeightOverride: 0, // 0 = adaptive (corpus-size based)
		DecayHalfLifeDays:    7.0,
		// DECOMMISSIONED in v1.2.0 (WS6): the bundled embedder sidecar owns
		// its runtime and is pinned by GGUF content hash, which supersedes
		// the legacy Ollama runtime-version drift guard. Empty by default
		// (check disabled); an operator on their own Ollama embedder can
		// still opt into version pinning by setting it.
		ExpectedEmbedderRuntime:  "",
		RerankerMinScore:         0.1,
		RerankerAuthorityBoost:   1.5,
		RerankerRecencyPenalty:   0.8,
		RerankerCollapseSpread:   0.05,
		LLMRerankerEnabled:       false,
		LLMRerankerMinCandidates: 5,
		LLMRerankerMaxCandidates: 8,
		LLMRerankerKeepTop:       5,
		Retention:                DefaultMemoryRetention(),
	}
}

// DefaultMemoryRetention returns the built-in memory lifecycle thresholds (the pre-KOP-286 values).
// A nil *MemoryRetentionConfig anywhere downstream means "use these".
func DefaultMemoryRetention() MemoryRetentionConfig {
	return MemoryRetentionConfig{
		DecayFactor: DefaultMemoryDecayFactor,
		DecayFloor:  DefaultMemoryDecayFloor,
		ColdDays:    DefaultMemoryColdDays,
		StaleDays:   DefaultMemoryStaleDays,
	}
}

// MemoryConfig holds memory budget settings as percentages (must sum to 100).
// WorkingBudgetPct is an alias for WorkingBudget for kopos compatibility.
type MemoryConfig struct {
	// WorkingBudget is working-memory budget %. (sum invariant)
	WorkingBudget float64 `json:"working_budget" toml:"working_budget" mapstructure:"working_budget"`
	// WorkingBudgetPct is alias; when non-zero, overwrites `working_budget` at load (`config_loader.go:96`). (overrides `working_budget`)
	WorkingBudgetPct float64 `json:"working_budget_pct,omitempty" toml:"working_budget_pct" mapstructure:"working_budget_pct"`
	// EpisodicBudget is episodic budget %. (sum invariant)
	EpisodicBudget float64 `json:"episodic_budget" toml:"episodic_budget" mapstructure:"episodic_budget"`
	// SemanticBudget is semantic budget %. (sum invariant)
	SemanticBudget float64 `json:"semantic_budget" toml:"semantic_budget" mapstructure:"semantic_budget"`
	// ProceduralBudget is procedural budget %. (sum invariant)
	ProceduralBudget float64 `json:"procedural_budget" toml:"procedural_budget" mapstructure:"procedural_budget"`
	// RelationshipBudget is relationship budget %. (sum invariant)
	RelationshipBudget float64 `json:"relationship_budget" toml:"relationship_budget" mapstructure:"relationship_budget"`
	// EmbeddingProvider is legacy embedder provider selection. (see `embedding_engine` resolution)
	EmbeddingProvider string `json:"embedding_provider,omitempty" toml:"embedding_provider" mapstructure:"embedding_provider"`
	// EmbeddingModel is embedding model.
	EmbeddingModel string `json:"embedding_model,omitempty" toml:"embedding_model" mapstructure:"embedding_model"`
	// EmbeddingEngine selects the embedder backend. "bundled-llama.cpp" (the canonical
	// runtime name; the bare token "bundled" is retired and accepted only as a legacy
	// alias on read) runs the kopos-managed llama-server sidecar over the pinned
	// nomic GGUF. Any other value selects a config-resolved provider. Empty is the
	// standing default and resolves to the bundled sidecar; a turnkey provider is never
	// auto-selected without an explicit memory.embedding_provider.
	EmbeddingEngine string `json:"embedding_engine,omitempty" toml:"embedding_engine" mapstructure:"embedding_engine"`
	// ExpectedEmbedderRuntime is the legacy Ollama runtime-version pin. It is
	// DECOMMISSIONED as a default in v1.2.0: the bundled embedder sidecar owns
	// its runtime and is pinned by GGUF content hash (see internal/llm
	// embedder_gguf.go), which supersedes the version-string drift guard the pin
	// provided for the old Ollama path. The field is retained (empty by default,
	// disabling the check) so an operator running their OWN Ollama embedder can
	// still opt into version pinning; the bundled default no longer needs it.
	ExpectedEmbedderRuntime string  `json:"expected_embedder_runtime,omitempty" toml:"expected_embedder_runtime" mapstructure:"expected_embedder_runtime"`
	HybridWeightOverride    float64 `json:"hybrid_weight_override" toml:"hybrid_weight_override" mapstructure:"hybrid_weight_override"` // 0 = adaptive (default); >0 = manual override
	// DecayHalfLifeDays is memory decay half-life.
	DecayHalfLifeDays float64 `json:"decay_half_life_days" toml:"decay_half_life_days" mapstructure:"decay_half_life_days"`
	// SimilarityThreshold is similarity cutoff.
	SimilarityThreshold    float64 `json:"similarity_threshold" toml:"similarity_threshold" mapstructure:"similarity_threshold"`
	RerankerMinScore       float64 `json:"reranker_min_score" toml:"reranker_min_score" mapstructure:"reranker_min_score"`                   // discard evidence below this (default 0.1)
	RerankerAuthorityBoost float64 `json:"reranker_authority_boost" toml:"reranker_authority_boost" mapstructure:"reranker_authority_boost"` // canonical source multiplier (default 1.5)
	RerankerRecencyPenalty float64 `json:"reranker_recency_penalty" toml:"reranker_recency_penalty" mapstructure:"reranker_recency_penalty"` // old entry multiplier (default 0.8)
	RerankerCollapseSpread float64 `json:"reranker_collapse_spread" toml:"reranker_collapse_spread" mapstructure:"reranker_collapse_spread"` // spread below which collapse detected (default 0.05)
	// LLMRerankerEnabled enables LLM reranker. (gates below)
	LLMRerankerEnabled bool `json:"llm_reranker_enabled" toml:"llm_reranker_enabled" mapstructure:"llm_reranker_enabled"`
	// LLMRerankerMinCandidates is min candidates to invoke LLM reranker. (with `enabled`)
	LLMRerankerMinCandidates int `json:"llm_reranker_min_candidates" toml:"llm_reranker_min_candidates" mapstructure:"llm_reranker_min_candidates"`
	// LLMRerankerMaxCandidates is max candidates to LLM reranker. (with `enabled`)
	LLMRerankerMaxCandidates int `json:"llm_reranker_max_candidates" toml:"llm_reranker_max_candidates" mapstructure:"llm_reranker_max_candidates"`
	// LLMRerankerKeepTop is keep-top after reranking. (with `enabled`)
	LLMRerankerKeepTop int `json:"llm_reranker_keep_top" toml:"llm_reranker_keep_top" mapstructure:"llm_reranker_keep_top"`
	// LLMRerankerModel is LLM reranker model. (with `enabled`)
	LLMRerankerModel string `json:"llm_reranker_model,omitempty" toml:"llm_reranker_model" mapstructure:"llm_reranker_model"`
	// EmbeddingBackfillBatch caps how many active-but-unembedded memories the
	// consolidation embedding-backfill re-embeds per cycle. 0 = the built-in default.
	// Raising it heals a large dark corpus (RCA CC-3) faster at the cost of more
	// embed calls per cycle; lowering it eases load on a slow local embedder.
	EmbeddingBackfillBatch int `json:"embedding_backfill_batch,omitempty" toml:"embedding_backfill_batch" mapstructure:"embedding_backfill_batch"`
	// RecallBatchMax bounds how many topics one batched recall_memory call may answer. Assembling
	// context one fact per call is what makes a multi-step task expensive before any work starts;
	// an unbounded batch trades that for a context-bloat problem, which is worse because it
	// degrades every later turn. 0 = auto (DefaultMemoryRecallBatchMax).
	RecallBatchMax int `json:"recall_batch_max" toml:"recall_batch_max" mapstructure:"recall_batch_max"`
	// TurnBudgetTokens is the memory, in tokens, that one turn may retrieve. 0 = auto
	// (DefaultMemoryTurnBudgetTokens). The tier budgets above divide it.
	TurnBudgetTokens int `json:"turn_budget_tokens" toml:"turn_budget_tokens" mapstructure:"turn_budget_tokens"`
	// ComplexBudgetFactor scales the turn budget for a complex question. 0 = auto (DefaultMemoryComplexBudgetFactor).
	ComplexBudgetFactor float64 `json:"complex_budget_factor" toml:"complex_budget_factor" mapstructure:"complex_budget_factor"`
	// LongConversationBudgetFactor scales the turn budget in a session longer than
	// long_conversation_turns. 0 = auto (DefaultMemoryLongConversationBudgetFactor).
	LongConversationBudgetFactor float64 `json:"long_conversation_budget_factor" toml:"long_conversation_budget_factor" mapstructure:"long_conversation_budget_factor"`
	// LongConversationTurns is the session length after which long_conversation_budget_factor
	// applies. 0 = auto (DefaultMemoryLongConversationTurns).
	LongConversationTurns int `json:"long_conversation_turns" toml:"long_conversation_turns" mapstructure:"long_conversation_turns"`
	// CandidateLimit is how many rows one search leg or tier query returns before fusion and
	// ranking. 0 = auto (DefaultMemoryCandidateLimit).
	CandidateLimit int `json:"candidate_limit" toml:"candidate_limit" mapstructure:"candidate_limit"`
	// RRFK is the k of reciprocal rank fusion. 0 = auto (DefaultMemoryRRFK).
	RRFK float64 `json:"rrf_k" toml:"rrf_k" mapstructure:"rrf_k"`
	// EvidenceTokens is the expected tokens of one evidence item; it caps the items kept. 0 = auto
	// (DefaultMemoryEvidenceTokens).
	EvidenceTokens int `json:"evidence_tokens" toml:"evidence_tokens" mapstructure:"evidence_tokens"`
	// EvidenceMinItems is the fewest evidence items kept. 0 = auto (DefaultMemoryEvidenceMinItems).
	EvidenceMinItems int `json:"evidence_min_items" toml:"evidence_min_items" mapstructure:"evidence_min_items"`
	// WorkingScanRows is how many recent working-memory rows of a session are read. 0 = auto
	// (DefaultMemoryWorkingScanRows).
	WorkingScanRows int `json:"working_scan_rows" toml:"working_scan_rows" mapstructure:"working_scan_rows"`
	// GraphScanRows is how many knowledge-graph facts are read before ranking. 0 = auto
	// (DefaultMemoryGraphScanRows).
	GraphScanRows int `json:"graph_scan_rows" toml:"graph_scan_rows" mapstructure:"graph_scan_rows"`
	// AmbientHours is how far back the recent episodic rows every turn gets as ambient context
	// reach. 0 = auto (DefaultMemoryAmbientHours).
	AmbientHours int `json:"ambient_hours" toml:"ambient_hours" mapstructure:"ambient_hours"`
	// AmbientRows is how many recent episodic rows every turn gets as ambient context. 0 = auto
	// (DefaultMemoryAmbientRows).
	AmbientRows int `json:"ambient_rows" toml:"ambient_rows" mapstructure:"ambient_rows"`
	// ProceduralStatRows is how many tool success counters the procedural tier reads. 0 = auto
	// (DefaultMemoryProceduralStatRows).
	ProceduralStatRows int `json:"procedural_stat_rows" toml:"procedural_stat_rows" mapstructure:"procedural_stat_rows"`
	// ProceduralItemRows is how many learned skills and procedural outcomes the procedural tier
	// reads. 0 = auto (DefaultMemoryProceduralItemRows).
	ProceduralItemRows int `json:"procedural_item_rows" toml:"procedural_item_rows" mapstructure:"procedural_item_rows"`
	// SkillMinSuccesses is how often a learned skill must have worked to be recalled. 0 = auto
	// (DefaultMemorySkillMinSuccesses).
	SkillMinSuccesses int `json:"skill_min_successes" toml:"skill_min_successes" mapstructure:"skill_min_successes"`
	// CharsPerToken converts the memory token budgets to characters. 0 = auto (DefaultMemoryCharsPerToken).
	CharsPerToken int `json:"chars_per_token" toml:"chars_per_token" mapstructure:"chars_per_token"`
	// FilteredSearchRows is how many rows the search returns per leg when a tier then keeps only its
	// own table (procedural, relationship). 0 = auto (DefaultMemoryFilteredSearchRows).
	FilteredSearchRows int `json:"filtered_search_rows" toml:"filtered_search_rows" mapstructure:"filtered_search_rows"`
	// EntityContextFacts is how many of the latest facts that name a person, an organization or a place
	// recall shows with it. 0 = auto (DefaultMemoryEntityContextFacts).
	EntityContextFacts int `json:"entity_context_facts" toml:"entity_context_facts" mapstructure:"entity_context_facts"`
	// PrincipalNames are the names of the principal. A fact that names one of them is about the
	// principal: the name is never stored as a contact (dreaming plan F5).
	PrincipalNames []string `json:"principal_names,omitempty" toml:"principal_names" mapstructure:"principal_names"`
	// Retention holds the thresholds that decay, demote and prune memory, with per-category overrides.
	Retention MemoryRetentionConfig `json:"retention" toml:"retention" mapstructure:"retention"`
	// FactExtraction sets fact extraction in idle curation (below in this file).
	FactExtraction MemoryFactExtractionConfig `json:"fact_extraction" toml:"fact_extraction" mapstructure:"fact_extraction"`
	// EpisodeSummary sets the episode summaries of idle curation (below in this file).
	EpisodeSummary MemoryEpisodeSummaryConfig `json:"episode_summary" toml:"episode_summary" mapstructure:"episode_summary"`
	// FactDurability sets which facts never fade, in idle curation (below in this file).
	FactDurability MemoryFactDurabilityConfig `json:"fact_durability" toml:"fact_durability" mapstructure:"fact_durability"`
	// CorrectionCapture sets the lessons that idle curation learns from corrections (below in this file).
	CorrectionCapture MemoryCorrectionCaptureConfig `json:"correction_capture" toml:"correction_capture" mapstructure:"correction_capture"`
	// SourceExtraction sets the facts that idle curation takes from mail, web and other tool results
	// (memory_sources.go).
	SourceExtraction MemorySourceExtractionConfig `json:"source_extraction" toml:"source_extraction" mapstructure:"source_extraction"`
	// Review sets the expiry of held memory candidates (memory_sources.go).
	Review MemoryReviewConfig `json:"review" toml:"review" mapstructure:"review"`
}

// MemoryRetrievalSettings is the memory retrieval part of MemoryConfig with every 0 = auto key
// resolved to its default. Read the settings through MemoryConfig.RetrievalSettings so the defaults
// live in one place.
type MemoryRetrievalSettings struct {
	TurnBudgetTokens             int
	ComplexBudgetFactor          float64
	LongConversationBudgetFactor float64
	LongConversationTurns        int
	CandidateLimit               int
	RRFK                         float64
	EvidenceTokens               int
	EvidenceMinItems             int
	WorkingScanRows              int
	GraphScanRows                int
	AmbientHours                 int
	AmbientRows                  int
	ProceduralStatRows           int
	ProceduralItemRows           int
	SkillMinSuccesses            int
	CharsPerToken                int
	FilteredSearchRows           int
	EntityContextFacts           int
}

// RetrievalSettings resolves the memory retrieval keys: a key of 0 takes its default.
func (m MemoryConfig) RetrievalSettings() MemoryRetrievalSettings {
	return MemoryRetrievalSettings{
		TurnBudgetTokens:             orDefault(m.TurnBudgetTokens, DefaultMemoryTurnBudgetTokens),
		ComplexBudgetFactor:          orDefault(m.ComplexBudgetFactor, DefaultMemoryComplexBudgetFactor),
		LongConversationBudgetFactor: orDefault(m.LongConversationBudgetFactor, DefaultMemoryLongConversationBudgetFactor),
		LongConversationTurns:        orDefault(m.LongConversationTurns, DefaultMemoryLongConversationTurns),
		CandidateLimit:               orDefault(m.CandidateLimit, DefaultMemoryCandidateLimit),
		RRFK:                         orDefault(m.RRFK, DefaultMemoryRRFK),
		EvidenceTokens:               orDefault(m.EvidenceTokens, DefaultMemoryEvidenceTokens),
		EvidenceMinItems:             orDefault(m.EvidenceMinItems, DefaultMemoryEvidenceMinItems),
		WorkingScanRows:              orDefault(m.WorkingScanRows, DefaultMemoryWorkingScanRows),
		GraphScanRows:                orDefault(m.GraphScanRows, DefaultMemoryGraphScanRows),
		AmbientHours:                 orDefault(m.AmbientHours, DefaultMemoryAmbientHours),
		AmbientRows:                  orDefault(m.AmbientRows, DefaultMemoryAmbientRows),
		ProceduralStatRows:           orDefault(m.ProceduralStatRows, DefaultMemoryProceduralStatRows),
		ProceduralItemRows:           orDefault(m.ProceduralItemRows, DefaultMemoryProceduralItemRows),
		SkillMinSuccesses:            orDefault(m.SkillMinSuccesses, DefaultMemorySkillMinSuccesses),
		CharsPerToken:                orDefault(m.CharsPerToken, DefaultMemoryCharsPerToken),
		FilteredSearchRows:           orDefault(m.FilteredSearchRows, DefaultMemoryFilteredSearchRows),
		EntityContextFacts:           orDefault(m.EntityContextFacts, DefaultMemoryEntityContextFacts),
	}
}

// DefaultMemoryRetrievalSettings is RetrievalSettings of a config that sets none of the keys.
func DefaultMemoryRetrievalSettings() MemoryRetrievalSettings {
	return MemoryConfig{}.RetrievalSettings()
}

func orDefault[T int | float64](v, def T) T {
	if v == 0 {
		return def
	}
	return v
}

// validateMemoryRetrieval rejects a negative memory retrieval key; 0 means the default.
func (c *Config) validateMemoryRetrieval() error {
	m := c.Memory
	for _, k := range []struct {
		name string
		v    float64
	}{
		{"turn_budget_tokens", float64(m.TurnBudgetTokens)},
		{"complex_budget_factor", m.ComplexBudgetFactor},
		{"long_conversation_budget_factor", m.LongConversationBudgetFactor},
		{"long_conversation_turns", float64(m.LongConversationTurns)},
		{"candidate_limit", float64(m.CandidateLimit)},
		{"rrf_k", m.RRFK},
		{"evidence_tokens", float64(m.EvidenceTokens)},
		{"evidence_min_items", float64(m.EvidenceMinItems)},
		{"working_scan_rows", float64(m.WorkingScanRows)},
		{"graph_scan_rows", float64(m.GraphScanRows)},
		{"ambient_hours", float64(m.AmbientHours)},
		{"ambient_rows", float64(m.AmbientRows)},
		{"procedural_stat_rows", float64(m.ProceduralStatRows)},
		{"procedural_item_rows", float64(m.ProceduralItemRows)},
		{"skill_min_successes", float64(m.SkillMinSuccesses)},
		{"chars_per_token", float64(m.CharsPerToken)},
		{"filtered_search_rows", float64(m.FilteredSearchRows)},
		{"entity_context_facts", float64(m.EntityContextFacts)},
		{"fact_extraction.entity_facts_per_request", float64(m.FactExtraction.EntityFactsPerRequest)},
		{"fact_extraction.entity_known_names", float64(m.FactExtraction.EntityKnownNames)},
		{"fact_extraction.units_per_run", float64(m.FactExtraction.UnitsPerRun)},
		{"fact_extraction.max_tokens", float64(m.FactExtraction.MaxTokens)},
		{"fact_extraction.context_runes", float64(m.FactExtraction.ContextRunes)},
		{"fact_extraction.max_attempts", float64(m.FactExtraction.MaxAttempts)},
		{"fact_extraction.turn_poll_millis", float64(m.FactExtraction.TurnPollMillis)},
		{"fact_extraction.image_max_tokens", float64(m.FactExtraction.ImageMaxTokens)},
		{"episode_summary.units_per_run", float64(m.EpisodeSummary.UnitsPerRun)},
		{"episode_summary.max_tokens", float64(m.EpisodeSummary.MaxTokens)},
		{"episode_summary.context_messages", float64(m.EpisodeSummary.ContextMessages)},
		{"episode_summary.context_runes", float64(m.EpisodeSummary.ContextRunes)},
		{"episode_summary.max_attempts", float64(m.EpisodeSummary.MaxAttempts)},
		{"fact_durability.units_per_run", float64(m.FactDurability.UnitsPerRun)},
		{"fact_durability.batch_size", float64(m.FactDurability.BatchSize)},
		{"fact_durability.max_tokens", float64(m.FactDurability.MaxTokens)},
		{"fact_durability.max_attempts", float64(m.FactDurability.MaxAttempts)},
		{"fact_durability.max_candidates", float64(m.FactDurability.MaxCandidates)},
	} {
		if k.v < 0 {
			return fmt.Errorf("%w: memory.%s must be 0 (auto) or positive, got %v", ErrConfig, k.name, k.v)
		}
	}
	return m.CorrectionCapture.validate()
}

// MemoryFactExtractionConfig sets fact extraction in idle memory curation (memory.fact_extraction).
//
// WHY. Memory did not store the facts the principal states: they stayed in session_messages,
// which memory search does not read (dreaming plan F1, issue #32). Curation now sends each
// principal message, with the assistant messages around it, to the local maintenance model and
// stores the typed facts it returns. The model and the prompt were chosen by a bake-off
// (docs/decisions/2026-12-09-fact-extraction-model.md). Every key is 0 = the default.
type MemoryFactExtractionConfig struct {
	// Disabled turns fact extraction off. Curation then records why the step did nothing.
	Disabled bool `json:"disabled,omitempty" toml:"disabled" mapstructure:"disabled"`
	// UnitsPerRun is how many principal messages one curation run extracts. The rest wait for the
	// next idle run, so a large backlog (the first run on an existing store) never holds the
	// model server for long. 0 = DefaultFactExtractionUnitsPerRun.
	UnitsPerRun int `json:"units_per_run" toml:"units_per_run" mapstructure:"units_per_run"`
	// MaxTokens caps the reply of one extraction request. 0 = DefaultFactExtractionMaxTokens.
	MaxTokens int `json:"max_tokens" toml:"max_tokens" mapstructure:"max_tokens"`
	// ContextRunes is how much of the assistant message before and after the principal message
	// the request carries. 0 = DefaultFactExtractionContextRunes.
	ContextRunes int `json:"context_runes" toml:"context_runes" mapstructure:"context_runes"`
	// MaxAttempts is how often a message whose extraction failed or did not parse is tried again.
	// A request cancelled because a turn started is not an attempt. 0 = DefaultFactExtractionMaxAttempts.
	MaxAttempts int `json:"max_attempts" toml:"max_attempts" mapstructure:"max_attempts"`
	// TurnPollMillis is how often a running extraction request checks whether a turn started; when
	// one did, the request is cancelled so the turn has the model server. 0 = DefaultFactExtractionTurnPollMillis.
	TurnPollMillis int `json:"turn_poll_millis" toml:"turn_poll_millis" mapstructure:"turn_poll_millis"`
	// ImagesDisabled turns off the description of photos the principal sent. A photo message is
	// then extracted from its text only, which for a photo without a caption is a placeholder.
	ImagesDisabled bool `json:"images_disabled,omitempty" toml:"images_disabled" mapstructure:"images_disabled"`
	// ImageMaxTokens caps the reply of one photo description request. 0 = DefaultFactExtractionImageMaxTokens.
	ImageMaxTokens int `json:"image_max_tokens" toml:"image_max_tokens" mapstructure:"image_max_tokens"`
	// EntityFactsPerRequest is how many extracted facts one entity typing request sends: the step that
	// finds the people, organizations and places a fact names. 0 = DefaultFactExtractionEntityFactsPerRequest.
	EntityFactsPerRequest int `json:"entity_facts_per_request" toml:"entity_facts_per_request" mapstructure:"entity_facts_per_request"`
	// EntityKnownNames is how many of the names memory holds (most named first) an entity typing
	// request lists, so the model can say that a new name is a nickname or another form of one of
	// them. 0 = DefaultFactExtractionEntityKnownNames.
	EntityKnownNames int `json:"entity_known_names" toml:"entity_known_names" mapstructure:"entity_known_names"`
}

// Defaults of memory.fact_extraction. The bake-off measured the request shape (max tokens,
// context) at these values.
const (
	DefaultFactExtractionUnitsPerRun    = 50
	DefaultFactExtractionMaxTokens      = 1024
	DefaultFactExtractionContextRunes   = 600
	DefaultFactExtractionMaxAttempts    = 3
	DefaultFactExtractionTurnPollMillis = 100
	// DefaultFactExtractionImageMaxTokens caps a photo description. It is twice the turn-time vision
	// cap (512): the description copies all text in the photo, and a document or receipt is long.
	DefaultFactExtractionImageMaxTokens = 1024
	// DefaultFactExtractionEntityFactsPerRequest keeps an entity typing reply well under MaxTokens.
	DefaultFactExtractionEntityFactsPerRequest = 20
	DefaultFactExtractionEntityKnownNames      = 50
)

// FactExtractionSettings is MemoryFactExtractionConfig with every 0 = default key resolved.
type FactExtractionSettings struct {
	Enabled               bool
	UnitsPerRun           int
	MaxTokens             int
	ContextRunes          int
	MaxAttempts           int
	TurnPoll              time.Duration
	Images                bool
	ImageMaxTokens        int
	EntityFactsPerRequest int
	EntityKnownNames      int
}

// Settings resolves the defaults, so they live in one place.
func (c MemoryFactExtractionConfig) Settings() FactExtractionSettings {
	return FactExtractionSettings{
		Enabled:               !c.Disabled,
		UnitsPerRun:           orDefault(c.UnitsPerRun, DefaultFactExtractionUnitsPerRun),
		MaxTokens:             orDefault(c.MaxTokens, DefaultFactExtractionMaxTokens),
		ContextRunes:          orDefault(c.ContextRunes, DefaultFactExtractionContextRunes),
		MaxAttempts:           orDefault(c.MaxAttempts, DefaultFactExtractionMaxAttempts),
		TurnPoll:              time.Duration(orDefault(c.TurnPollMillis, DefaultFactExtractionTurnPollMillis)) * time.Millisecond,
		Images:                !c.ImagesDisabled,
		ImageMaxTokens:        orDefault(c.ImageMaxTokens, DefaultFactExtractionImageMaxTokens),
		EntityFactsPerRequest: orDefault(c.EntityFactsPerRequest, DefaultFactExtractionEntityFactsPerRequest),
		EntityKnownNames:      orDefault(c.EntityKnownNames, DefaultFactExtractionEntityKnownNames),
	}
}

// MemoryEpisodeSummaryConfig sets the episode summaries of idle memory curation
// (memory.episode_summary).
//
// WHY. An episode summary recorded how a turn ran, not what it was about: the goal was the first
// sentence of the message, so a follow-up ("The ride") had no meaning, and no row held the answer,
// a commitment or an open question (dreaming plan F2, docs/design/dreaming-f2-episodes.md).
// Curation now sends each finished turn, with the earlier messages of its sitting, to the
// maintenance model and stores the summary it returns. Every key is 0 = the default.
type MemoryEpisodeSummaryConfig struct {
	// Disabled turns episode summaries off. Curation then records why the step did nothing.
	Disabled bool `json:"disabled,omitempty" toml:"disabled" mapstructure:"disabled"`
	// UnitsPerRun is how many turns one curation run summarizes. The rest wait for the next idle
	// run. 0 = DefaultEpisodeSummaryUnitsPerRun.
	UnitsPerRun int `json:"units_per_run" toml:"units_per_run" mapstructure:"units_per_run"`
	// MaxTokens caps the reply of one summary request. 0 = DefaultEpisodeSummaryMaxTokens.
	MaxTokens int `json:"max_tokens" toml:"max_tokens" mapstructure:"max_tokens"`
	// ContextMessages is how many earlier messages of the same sitting the request carries, so a
	// follow-up gets its meaning. 0 = DefaultEpisodeSummaryContextMessages.
	ContextMessages int `json:"context_messages" toml:"context_messages" mapstructure:"context_messages"`
	// ContextRunes is how much of each message (the turn and its context) the request carries.
	// 0 = DefaultEpisodeSummaryContextRunes.
	ContextRunes int `json:"context_runes" toml:"context_runes" mapstructure:"context_runes"`
	// MaxAttempts is how often a turn whose summary failed or did not parse is tried again. A
	// request cancelled because a turn started is not an attempt. 0 = DefaultEpisodeSummaryMaxAttempts.
	MaxAttempts int `json:"max_attempts" toml:"max_attempts" mapstructure:"max_attempts"`
}

// Defaults of memory.episode_summary.
const (
	DefaultEpisodeSummaryUnitsPerRun = 50
	// DefaultEpisodeSummaryMaxTokens: the reply is four short fields; half the extraction cap.
	DefaultEpisodeSummaryMaxTokens = 512
	// DefaultEpisodeSummaryContextMessages is three earlier exchanges of the sitting.
	DefaultEpisodeSummaryContextMessages = 6
	// DefaultEpisodeSummaryContextRunes matches the reply context of fact extraction.
	DefaultEpisodeSummaryContextRunes = DefaultFactExtractionContextRunes
	DefaultEpisodeSummaryMaxAttempts  = DefaultFactExtractionMaxAttempts
)

// EpisodeSummarySettings is MemoryEpisodeSummaryConfig with every 0 = default key resolved.
type EpisodeSummarySettings struct {
	Enabled         bool
	UnitsPerRun     int
	MaxTokens       int
	ContextMessages int
	ContextRunes    int
	MaxAttempts     int
}

// Settings resolves the defaults, so they live in one place.
func (c MemoryEpisodeSummaryConfig) Settings() EpisodeSummarySettings {
	return EpisodeSummarySettings{
		Enabled:         !c.Disabled,
		UnitsPerRun:     orDefault(c.UnitsPerRun, DefaultEpisodeSummaryUnitsPerRun),
		MaxTokens:       orDefault(c.MaxTokens, DefaultEpisodeSummaryMaxTokens),
		ContextMessages: orDefault(c.ContextMessages, DefaultEpisodeSummaryContextMessages),
		ContextRunes:    orDefault(c.ContextRunes, DefaultEpisodeSummaryContextRunes),
		MaxAttempts:     orDefault(c.MaxAttempts, DefaultEpisodeSummaryMaxAttempts),
	}
}

// MemoryFactDurabilityConfig sets the durable facts of idle memory curation (memory.fact_durability).
//
// WHY. Every unreinforced fact decayed until it was pruned, the principal's home and family
// included. Curation now asks the maintenance model which facts stay true until the principal
// changes them; those never decay, and only a newer durable fact supersedes one
// (docs/design/dreaming-durable-facts.md). Every key is 0 = the default.
type MemoryFactDurabilityConfig struct {
	// Disabled turns the step off. Facts then stay undecided and decay as before.
	Disabled bool `json:"disabled,omitempty" toml:"disabled" mapstructure:"disabled"`
	// UnitsPerRun is how many facts one curation run decides. 0 = DefaultFactDurabilityUnitsPerRun.
	UnitsPerRun int `json:"units_per_run" toml:"units_per_run" mapstructure:"units_per_run"`
	// BatchSize is how many facts one decision request carries. 0 = DefaultFactDurabilityBatchSize.
	BatchSize int `json:"batch_size" toml:"batch_size" mapstructure:"batch_size"`
	// MaxTokens caps the reply of one request. 0 = DefaultFactDurabilityMaxTokens.
	MaxTokens int `json:"max_tokens" toml:"max_tokens" mapstructure:"max_tokens"`
	// MaxAttempts is how often a fact whose decision failed or did not parse is tried again. A
	// request cancelled because a turn started is not an attempt. 0 = DefaultFactDurabilityMaxAttempts.
	MaxAttempts int `json:"max_attempts" toml:"max_attempts" mapstructure:"max_attempts"`
	// MaxCandidates is how many older durable facts one supersession request shows with a new
	// durable fact. 0 = DefaultFactDurabilityMaxCandidates.
	MaxCandidates int `json:"max_candidates" toml:"max_candidates" mapstructure:"max_candidates"`
}

// Defaults of memory.fact_durability.
const (
	DefaultFactDurabilityUnitsPerRun = 100
	// DefaultFactDurabilityBatchSize: one numbered sentence a line, about 25 tokens each.
	DefaultFactDurabilityBatchSize = 20
	// DefaultFactDurabilityMaxTokens: the reply is a list of numbers.
	DefaultFactDurabilityMaxTokens   = 256
	DefaultFactDurabilityMaxAttempts = DefaultFactExtractionMaxAttempts
	// DefaultFactDurabilityMaxCandidates bounds one supersession request to about 1,000 tokens.
	DefaultFactDurabilityMaxCandidates = 40
)

// FactDurabilitySettings is MemoryFactDurabilityConfig with every 0 = default key resolved.
type FactDurabilitySettings struct {
	Enabled       bool
	UnitsPerRun   int
	BatchSize     int
	MaxTokens     int
	MaxAttempts   int
	MaxCandidates int
}

// Settings resolves the defaults, so they live in one place.
func (c MemoryFactDurabilityConfig) Settings() FactDurabilitySettings {
	return FactDurabilitySettings{
		Enabled:       !c.Disabled,
		UnitsPerRun:   orDefault(c.UnitsPerRun, DefaultFactDurabilityUnitsPerRun),
		BatchSize:     orDefault(c.BatchSize, DefaultFactDurabilityBatchSize),
		MaxTokens:     orDefault(c.MaxTokens, DefaultFactDurabilityMaxTokens),
		MaxAttempts:   orDefault(c.MaxAttempts, DefaultFactDurabilityMaxAttempts),
		MaxCandidates: orDefault(c.MaxCandidates, DefaultFactDurabilityMaxCandidates),
	}
}
