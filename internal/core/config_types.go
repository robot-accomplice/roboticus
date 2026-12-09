package core

// ToolSearchConfig controls the query-time semantic tool-pruning pass.
//
// and the Rust implementation (runtime owner).
// Rust hard-codes these at runtime — no TOML section exists there. Go
// exposes them as an operator-overridable config as a deliberate Go
// improvement (recorded in docs/parity-forensics/systems/02-...md under
// Intentional Deviations), because on-machine context ceilings vary
// widely by model and operators need to tune top_k/token_budget without
// a rebuild.
type ToolSearchConfig struct {
	// TopK is the maximum number of tools kept after ranking, regardless
	// of token budget. Rust default: 15. Zero falls back to the default.
	TopK int `json:"top_k" toml:"top_k" mapstructure:"top_k"`

	// TokenBudget is the cumulative token cap for the selected tool set.
	// Rust default: 4000. Zero falls back to the default.
	TokenBudget int `json:"token_budget" toml:"token_budget" mapstructure:"token_budget"`

	// AlwaysInclude names tools pinned into the selected set regardless
	// of score. Rust pins a 12-item operational-tools list at runtime
	// (see the Rust implementation).
	// Go pins only names that exist in Go's registry — pinning a name
	// that isn't registered is a silent no-op and hides the intent.
	// Go's default list is the functional analogue: memory recall
	// primitives plus operational introspection tools. Names beyond
	// Rust's list that exist in Go (e.g. get_subagent_status)
	// are included because they serve the same purpose Rust's pinned
	// tools serve — keeping memory + subagent/skill reach reachable at
	// every turn regardless of the query.
	//
	// Empty list disables pinning entirely; the default list is applied
	// when this field is unset.
	AlwaysInclude []string `json:"always_include" toml:"always_include" mapstructure:"always_include"`
}

// MCPConfig holds MCP (Model Context Protocol) server configuration.
type MCPConfig struct {
	Servers []MCPServerEntry `json:"servers" toml:"servers" mapstructure:"servers"`
}

// MCPServerEntry defines an MCP server to connect to.
type MCPServerEntry struct {
	// Name is the unique identifier for this MCP server; it keys the server's keystore entries.
	Name string `json:"name" toml:"name" mapstructure:"name"`
	// Transport is how the server is reached: "stdio" (launch a local process) or "sse"
	// (connect to a URL).
	Transport string `json:"transport" toml:"transport" mapstructure:"transport"`
	// Command is the executable launched for a stdio server (with transport="stdio").
	Command string `json:"command" toml:"command" mapstructure:"command"`
	// Args are the arguments passed to Command (with transport="stdio").
	Args []string `json:"args" toml:"args" mapstructure:"args"`
	// URL is the endpoint for an sse server (with transport="sse").
	URL string `json:"url" toml:"url" mapstructure:"url"`
	// Env are extra environment variables set for a stdio server process.
	Env map[string]string `json:"env" toml:"env" mapstructure:"env"`
	// Enabled turns this MCP server on; a disabled entry stays in config but is not connected.
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// AuthTokenEnv names the environment variable holding a bearer token for the server.
	AuthTokenEnv string `json:"auth_token_env,omitempty" toml:"auth_token_env" mapstructure:"auth_token_env"`
	// ToolAllowlist restricts which of the server's tools are exposed to the agent. Empty
	// exposes all of them.
	ToolAllowlist []string `json:"tool_allowlist,omitempty" toml:"tool_allowlist" mapstructure:"tool_allowlist"`
	// ParallelToolCalls lets the agent run this server's tools concurrently within one model response.
	// Off by default; set it only for a server that tolerates concurrent calls.
	ParallelToolCalls bool `json:"parallel_tool_calls,omitempty" toml:"parallel_tool_calls" mapstructure:"parallel_tool_calls"`
	// OAuth marks a server authorized via the turnkey OAuth flow (`mcp auth <name>`):
	// the access/refresh token lives in the keystore (key "mcp_oauth_<name>"), and the
	// runtime applies + auto-refreshes it on connect. OAuthClientID/OAuthTokenURL are
	// the dynamically-registered client id and the token endpoint used to refresh; they
	// are non-secret, so they persist in config while the token stays in the keystore.
	OAuth bool `json:"oauth,omitempty" toml:"oauth" mapstructure:"oauth"`
	// OAuthClientID is the dynamically-registered client id used to refresh the OAuth token. Non-secret, so it persists in config while the token stays in the keystore (with oauth).
	OAuthClientID string `json:"oauth_client_id,omitempty" toml:"oauth_client_id" mapstructure:"oauth_client_id"`
	// OAuthTokenURL is the token endpoint used to refresh the OAuth token (with oauth).
	OAuthTokenURL string `json:"oauth_token_url,omitempty" toml:"oauth_token_url" mapstructure:"oauth_token_url"`
}

// AbuseConfig controls the abuse tracking system.
type AbuseConfig struct {
	// Enabled is abuse tracking. (gates below)
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// WindowMinutes is tracking window. (with `enabled`)
	WindowMinutes int `json:"window_minutes" toml:"window_minutes" mapstructure:"window_minutes"`
	// SlowdownThreshold is score triggering slowdown. (with `enabled`)
	SlowdownThreshold float64 `json:"slowdown_threshold" toml:"slowdown_threshold" mapstructure:"slowdown_threshold"`
	// QuarantineThreshold is score triggering quarantine. (with `enabled`)
	QuarantineThreshold float64 `json:"quarantine_threshold" toml:"quarantine_threshold" mapstructure:"quarantine_threshold"`
}

// RateLimitConfig controls per-IP HTTP rate limiting.
type RateLimitConfig struct {
	// Enabled is per-IP HTTP rate limiting. (gates below)
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// RequestsPerWindow is requests per window. (with `enabled`)
	RequestsPerWindow int `json:"requests_per_window" toml:"requests_per_window" mapstructure:"requests_per_window"`
	// WindowSeconds is window length. (with `enabled`)
	WindowSeconds int `json:"window_seconds" toml:"window_seconds" mapstructure:"window_seconds"`
}

// AgentConfig holds agent identity and workspace settings.
type AgentConfig struct {
	// Name is the agent display name. Required (validateAgent).
	Name string `json:"name" toml:"name" mapstructure:"name"`
	// ID is the agent identity id. Required (validateAgent).
	ID string `json:"id" toml:"id" mapstructure:"id"`
	// Workspace is the agent workspace root (tilde-expanded on load).
	Workspace string `json:"workspace" toml:"workspace" mapstructure:"workspace"`
	// AutonomyMaxReactTurns is the max ReAct turns per autonomous run. 0 = auto (DefaultMaxReactTurns).
	// This is the operator's real lever on run length: a ceiling below ~30 ends a complex web
	// workflow mid-flow.
	AutonomyMaxReactTurns int `json:"autonomy_max_react_turns" toml:"autonomy_max_react_turns" mapstructure:"autonomy_max_react_turns"`

	// ToolResultContextTokens bounds what ONE tool result may inject into the model's context.
	// Overflow is parked on the task scratchpad and referenced, never silently dropped: an agent
	// that does not know content was withheld cannot ask for it and re-runs the tool instead.
	// 0 = auto (1/8 of the model's window, else DefaultToolResultContextTokens); negative disables
	// bounding entirely.
	ToolResultContextTokens int `json:"tool_result_context_tokens" toml:"tool_result_context_tokens" mapstructure:"tool_result_context_tokens"`
	// ParallelToolWorkers bounds how many parallel-safe tool calls from ONE model response run at
	// once. 0 = auto (DefaultParallelToolWorkers); negative turns the feature off, so every call
	// runs serially as before.
	ParallelToolWorkers int `json:"parallel_tool_workers" toml:"parallel_tool_workers" mapstructure:"parallel_tool_workers"`
	// AutonomyMaxTurnDurationSecs is the per-turn wall-clock ceiling in seconds. Must be > 0.
	AutonomyMaxTurnDurationSecs int `json:"autonomy_max_turn_duration_seconds" toml:"autonomy_max_turn_duration_seconds" mapstructure:"autonomy_max_turn_duration_seconds"`
	// LogLevel is the zerolog level (trace/debug/info/warn/error/fatal via ParseLogLevel; unknown -> info).
	LogLevel string `json:"log_level" toml:"log_level" mapstructure:"log_level"`
	// LogFormat is the log output format: console (default, human-readable) | json (structured, for log aggregation).
	LogFormat string `json:"log_format" toml:"log_format" mapstructure:"log_format"`
	// DelegationEnabled enables subagent delegation; gates the delegation thresholds below.
	DelegationEnabled bool `json:"delegation_enabled" toml:"delegation_enabled" mapstructure:"delegation_enabled"`
	// DelegationMinComplexity is the min task complexity to delegate (with delegation_enabled).
	DelegationMinComplexity float64 `json:"delegation_min_complexity" toml:"delegation_min_complexity" mapstructure:"delegation_min_complexity"`
	// DelegationMinUtilityMargin is the min utility margin to delegate (Rust parity, 0.15 default), with delegation_enabled.
	DelegationMinUtilityMargin float64 `json:"delegation_min_utility_margin" toml:"delegation_min_utility_margin" mapstructure:"delegation_min_utility_margin"`
	// SpecialistRequiresApproval gates specialist-agent creation on approval (Rust parity, true default).
	SpecialistRequiresApproval bool `json:"specialist_creation_requires_approval" toml:"specialist_creation_requires_approval" mapstructure:"specialist_creation_requires_approval"`
	// CompositionPolicy is the multi-agent orchestration strategy (empty -> default).
	CompositionPolicy string `json:"composition_policy" toml:"composition_policy" mapstructure:"composition_policy"`
	// SkillCreationRigor is the rigor of the skill-creation pipeline (Rust parity; empty -> default).
	SkillCreationRigor string `json:"skill_creation_rigor" toml:"skill_creation_rigor" mapstructure:"skill_creation_rigor"`
	// OutputValidationPolicy is the output-validation policy (Rust parity; empty -> default); gates output_validation_sample_rate.
	OutputValidationPolicy string `json:"output_validation_policy" toml:"output_validation_policy" mapstructure:"output_validation_policy"`
	// OutputValidationSampleRate is the fraction of outputs validated under the sample policy (Rust parity, 0.1 default).
	OutputValidationSampleRate float64 `json:"output_validation_sample_rate" toml:"output_validation_sample_rate" mapstructure:"output_validation_sample_rate"`
	// MaxOutputRetries is the max output-revalidation retries (Rust parity, 2 default).
	MaxOutputRetries int `json:"max_output_retries" toml:"max_output_retries" mapstructure:"max_output_retries"`
	// RetirementSuccessThreshold is the success ratio below which a specialist is retired (Rust parity, 0.7 default), with retirement_min_delegations.
	RetirementSuccessThreshold float64 `json:"retirement_success_threshold" toml:"retirement_success_threshold" mapstructure:"retirement_success_threshold"`
	// RetirementMinDelegations is the min delegations before retirement eligibility (Rust parity, 10 default).
	RetirementMinDelegations int `json:"retirement_min_delegations" toml:"retirement_min_delegations" mapstructure:"retirement_min_delegations"`
	// SlowPathInformEnabled switches the proactive in-flight "still working" notice on and off.
	//
	// The notice exists for feedback_failure_ux_inform_not_giveup: a turn that runs long must not
	// be silent. The cost is that it is FRAMEWORK text, not model text, and it is a SECOND
	// outbound message for one prompt. On loyd 2026-11-20 both costs landed on one turn: the user
	// read "Working through this now" and then, 8s later, the model's actual greeting.
	//
	// Default FALSE: the notice costs the user nothing but a silent wait, and latency may only be
	// introduced when the value is undeniable. Turning it ON is the experiment.
	SlowPathInformEnabled bool `json:"slow_path_inform_enabled" toml:"slow_path_inform_enabled" mapstructure:"slow_path_inform_enabled"`
	// MechanicModel is the model for the mechanic's background LLM callers: the
	// workspace judge and the scratchpad distiller (empty -> default route).
	// It was named grounding_judge_model until the per-turn grounding judge was
	// deleted; the mechanic was the only surviving reader, so the key now names
	// the subsystem that actually routes on it.
	MechanicModel string `json:"mechanic_model" toml:"mechanic_model" mapstructure:"mechanic_model"`
	// HomeLocation is the agent's default physical location (e.g. "Zurich,
	// Switzerland"). Empty means unset. Scheduled tasks authored from natural
	// language may carry an unbound placeholder ("current location") that a web
	// provider resolves to its own default (a datacenter city); at execution the
	// scheduler binds such placeholders to this value so location-relative tasks
	// target the real place. See internal/schedule/location_binding.go.
	HomeLocation string `json:"home_location" toml:"home_location" mapstructure:"home_location"`
}

// ServerConfig holds HTTP server settings.
type ServerConfig struct {
	// Port is HTTP listen port.
	Port int `json:"port" toml:"port" mapstructure:"port"`
	// Bind is bind address.
	Bind string `json:"bind" toml:"bind" mapstructure:"bind"`
	// LogDir is log directory (tilde-expanded).
	LogDir string `json:"log_dir" toml:"log_dir" mapstructure:"log_dir"`
	// CronMaxConcurrency is max concurrent cron jobs.
	CronMaxConcurrency int `json:"cron_max_concurrency" toml:"cron_max_concurrency" mapstructure:"cron_max_concurrency"`
	// APIKey is the HTTP API bearer key. When set, every /api request must present it in
	// x-api-key or Authorization: Bearer; loopback alone is not enough. The dashboard page is
	// served to loopback only and carries a single-use /ws ticket, so the operator keeps the
	// dashboard without the key. CLI clients send it from --api-key or KOPOS_API_KEY. A local
	// process can still load the dashboard and take its ticket: the key protects against
	// non-loopback callers. Unset, the API admits loopback callers only.
	APIKey string `json:"api_key" toml:"api_key" mapstructure:"api_key"`
	// LogMaxDays is log-file retention.
	LogMaxDays int `json:"log_max_days" toml:"log_max_days" mapstructure:"log_max_days"`
	// TrustedProxyCIDRs is proxies trusted for client-IP extraction.
	TrustedProxyCIDRs []string `json:"trusted_proxy_cidrs" toml:"trusted_proxy_cidrs" mapstructure:"trusted_proxy_cidrs"`
	// RateLimitRequests is global request budget per window. (with `rate_limit_window_secs`)
	RateLimitRequests int `json:"rate_limit_requests" toml:"rate_limit_requests" mapstructure:"rate_limit_requests"`
	// RateLimitWindowSecs is global rate-limit window. (with above)
	RateLimitWindowSecs int `json:"rate_limit_window_secs" toml:"rate_limit_window_secs" mapstructure:"rate_limit_window_secs"`
	// PerIPRateLimitRequests is per-IP request budget per window.
	PerIPRateLimitRequests int `json:"per_ip_rate_limit_requests" toml:"per_ip_rate_limit_requests" mapstructure:"per_ip_rate_limit_requests"`
	// PerActorRateLimitRequests is per-actor request budget per window.
	PerActorRateLimitRequests int `json:"per_actor_rate_limit_requests" toml:"per_actor_rate_limit_requests" mapstructure:"per_actor_rate_limit_requests"`
}

// DatabaseConfig holds SQLite connection settings.
type DatabaseConfig struct {
	// Path is SQLite DB path (tilde-expanded); also derives `InstanceDir`.
	Path string `json:"path" toml:"path" mapstructure:"path"`
}

// SessionConfig holds session scoping and timeout settings.
type SessionConfig struct {
	// ScopeMode is session scoping.
	ScopeMode string `json:"scope_mode" toml:"scope_mode" mapstructure:"scope_mode"`
	// TTLSeconds is session TTL.
	TTLSeconds int `json:"ttl_seconds" toml:"ttl_seconds" mapstructure:"ttl_seconds"`
	// ResetSchedule is optional session reset schedule.
	ResetSchedule string `json:"reset_schedule,omitempty" toml:"reset_schedule" mapstructure:"reset_schedule"`
	// ToolWorkLedgerEntries is how many prior tool actions a rebuilt session replays to the model
	// as work already done. Only user/assistant/system messages are persisted, so without this a
	// session rebuilt after a suspend, restart, or approval has no record of what the agent
	// actually did and redoes it. 0 = auto (DefaultToolWorkLedgerEntries); negative disables the
	// ledger entirely.
	ToolWorkLedgerEntries int `json:"tool_work_ledger_entries" toml:"tool_work_ledger_entries" mapstructure:"tool_work_ledger_entries"`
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
	// AmbientHours and AmbientRows bound the recent episodic rows every turn gets as ambient
	// context. 0 = auto (DefaultMemoryAmbientHours, DefaultMemoryAmbientRows).
	AmbientHours int `json:"ambient_hours" toml:"ambient_hours" mapstructure:"ambient_hours"`
	AmbientRows  int `json:"ambient_rows" toml:"ambient_rows" mapstructure:"ambient_rows"`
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
	// Retention holds the thresholds that decay, demote and prune memory, with per-category overrides.
	Retention MemoryRetentionConfig `json:"retention" toml:"retention" mapstructure:"retention"`
}

// CacheConfig holds prompt-compression settings. The semantic response cache
// it once configured was removed in v1.1.1; the [cache] section name is kept
// so existing configs keep resolving their compression keys.
type CacheConfig struct {
	// PromptCompression enables prompt compression. (with target ratio)
	PromptCompression bool `json:"prompt_compression" toml:"prompt_compression" mapstructure:"prompt_compression"`
	// CompressionTargetRatio is target compression ratio. (with above)
	CompressionTargetRatio float64 `json:"compression_target_ratio" toml:"compression_target_ratio" mapstructure:"compression_target_ratio"`
}

// TreasuryConfig holds financial policy limits.
type TreasuryConfig struct {
	// DailyCap is the daily spend cap. It is an ALIAS: on load it is resolved against
	// `daily_transfer_limit`, the key the x402 gate actually enforces, and the MORE
	// RESTRICTIVE of the two wins. Both names then report the enforced value, so a reader
	// of either sees the cap that is really in force.
	DailyCap float64 `json:"daily_cap" toml:"daily_cap" mapstructure:"daily_cap"`
	// PerPaymentCap is per-payment cap.
	PerPaymentCap float64 `json:"per_payment_cap" toml:"per_payment_cap" mapstructure:"per_payment_cap"`
	// TransferLimit is the per-hour transfer cap. It is an ALIAS: on load it is resolved
	// against `hourly_transfer_limit`, the key the x402 gate actually enforces, and the MORE
	// RESTRICTIVE of the two wins.
	TransferLimit float64 `json:"transfer_limit" toml:"transfer_limit" mapstructure:"transfer_limit"`
	// MinimumReserve is minimum wallet reserve.
	MinimumReserve float64 `json:"minimum_reserve" toml:"minimum_reserve" mapstructure:"minimum_reserve"`
	// HourlyTransferLimit is hourly transfer limit.
	HourlyTransferLimit float64 `json:"hourly_transfer_limit" toml:"hourly_transfer_limit" mapstructure:"hourly_transfer_limit"`
	// DailyTransferLimit is daily transfer limit.
	DailyTransferLimit float64 `json:"daily_transfer_limit" toml:"daily_transfer_limit" mapstructure:"daily_transfer_limit"`
	// DailyInferenceBudget is the daily LLM inference spend cap in USD. 0 = unset, no ceiling.
	//
	// ENFORCED at llm.Service.checkInferenceBudget, on every completion, for every service in
	// the process. On reaching it the run STOPS: the budget is a budget. There used to be an
	// operator ask on attended runs, which blocked the inference call on an approval decision
	// for up to approvals.timeout_seconds -- the whole turn budget, so the ask could cost more
	// wall clock than the work it was rescuing. That wait is deleted. A spend total that cannot
	// be read stops the turn too, rather than being read as zero spent.
	DailyInferenceBudget float64           `json:"daily_inference_budget" toml:"daily_inference_budget" mapstructure:"daily_inference_budget"`
	RevenueSwap          RevenueSwapConfig `json:"revenue_swap" toml:"revenue_swap" mapstructure:"revenue_swap"`
}

// WalletConfig holds crypto wallet settings.
type WalletConfig struct {
	// Path is encrypted wallet file (tilde-expanded).
	Path string `json:"path" toml:"path" mapstructure:"path"`
	// ChainID is EVM chain id.
	ChainID uint64 `json:"chain_id" toml:"chain_id" mapstructure:"chain_id"`
	// RPCURL is chain RPC endpoint. (scheme+host validated (`validateWallet`))
	RPCURL             string `json:"rpc_url" toml:"rpc_url" mapstructure:"rpc_url"`
	BalancePollSeconds int    `json:"balance_poll_seconds" toml:"balance_poll_seconds" mapstructure:"balance_poll_seconds"` // 0 = disabled, default 60
	// USDCAddress is the USDC ERC-20 contract for this chain, used by the x402
	// autonomous-payment minimum-reserve gate to read the spendable balance. When
	// empty, the reserve gate is disabled (per-payment + hourly/daily still
	// enforce) and the daemon warns at activation.
	USDCAddress string `json:"usdc_address,omitempty" toml:"usdc_address" mapstructure:"usdc_address"`
}

// PluginsConfig holds plugin discovery settings.
type PluginsConfig struct {
	// Dir is plugin directory (tilde-expanded).
	Dir string `json:"dir" toml:"dir" mapstructure:"dir"`
	// Allow is plugin allowlist.
	Allow []string `json:"allow,omitempty" toml:"allow" mapstructure:"allow"`
	// Deny is plugin denylist.
	Deny []string `json:"deny,omitempty" toml:"deny" mapstructure:"deny"`
	// StrictPermissions enforces strict plugin permissions.
	StrictPermissions bool `json:"strict_permissions" toml:"strict_permissions" mapstructure:"strict_permissions"`
	// CatalogURL is plugin catalog URL.
	CatalogURL string `json:"catalog_url" toml:"catalog_url" mapstructure:"catalog_url"`
}

// AppsConfig holds the source for installable app packages (the kopos-apps
// collection). Source is either an archive URL (.tar.gz/.zip, the default) or a
// local checkout directory; `apps install <name>` resolves the named app against it.
type AppsConfig struct {
	// Source is installable-app package source.
	Source string `json:"source" toml:"source" mapstructure:"source"`
}

// SecurityConfig holds filesystem and sandbox settings.
// NOTE: workspace_only and deny_on_empty_allowlist live ONLY in Filesystem sub-config.
// Top-level fields removed to eliminate contradictory dual-config.
type SecurityConfig struct {
	// AllowedPaths is filesystem allowlist (tilde-expanded; auto-augmented with vault + script paths in `NormalizePaths`).
	AllowedPaths []string `json:"allowed_paths" toml:"allowed_paths" mapstructure:"allowed_paths"`
	// InterpreterAllow is allowed script interpreters (top-level). (no consumer found in scan (see A-4; `skills.allowed_interpreters` is the wired knob))
	InterpreterAllow []string `json:"interpreter_allow" toml:"interpreter_allow" mapstructure:"interpreter_allow"`
	// ScriptAllowedPaths is paths scripts may access.
	ScriptAllowedPaths []string `json:"script_allowed_paths" toml:"script_allowed_paths" mapstructure:"script_allowed_paths"`
	// ThreatCautionCeiling is authority cap when a message is judged "caution". Load-time heal converges invalid/legacy values to `External`.
	ThreatCautionCeiling string `json:"threat_caution_ceiling,omitempty" toml:"threat_caution_ceiling" mapstructure:"threat_caution_ceiling"`
	// AllowlistAuthority is authority granted to allowlisted peers. (healed + validated)
	AllowlistAuthority string `json:"allowlist_authority,omitempty" toml:"allowlist_authority" mapstructure:"allowlist_authority"`
	// TrustedAuthority is authority granted via trusted-sender grant. (healed + validated)
	TrustedAuthority string `json:"trusted_authority,omitempty" toml:"trusted_authority" mapstructure:"trusted_authority"`
	// APIAuthority is authority granted to API/dashboard actors. (healed + validated)
	APIAuthority        string `json:"api_authority,omitempty" toml:"api_authority" mapstructure:"api_authority"`
	ScriptFsConfinement bool   `json:"script_fs_confinement" toml:"script_fs_confinement" mapstructure:"script_fs_confinement"` // Confine scripts to workspace directory
	// UntrustedTaint limits a turn after text that an outside author wrote enters it: mail,
	// calendar, web pages, Slack reads and MCP results (KOP-311). A tainted turn cannot run a
	// RiskDangerous tool, and an outward tool whose argument came from that text needs approval.
	// Default true. false turns the gate off for this agent, and boot logs a warning.
	UntrustedTaint bool `json:"untrusted_taint" toml:"untrusted_taint" mapstructure:"untrusted_taint"`
	// TrustedSenderIDs lists sender/chat IDs that receive Operator authority via
	// the SecurityClaim resolver's TrustedAuthority grant. Matches Rust's
	// channels.trusted_sender_ids configuration.
	TrustedSenderIDs []string `json:"trusted_sender_ids,omitempty" toml:"trusted_sender_ids" mapstructure:"trusted_sender_ids"`
	// OperatorSenderIDs lists the sender/chat IDs that ARE the operator (the
	// agent's owner), captured at onboarding. A match grants the top human
	// authority via the SecurityClaim resolver's operator-identity grant —
	// distinct from the manual trusted_sender_ids escape hatch and from the
	// allowlist (non-operator allowlisted peers stay Peer). This makes the
	// operator's own channel operator-level without manual wiring.
	OperatorSenderIDs []string `json:"operator_sender_ids,omitempty" toml:"operator_sender_ids" mapstructure:"operator_sender_ids"`
	// Filesystem is a nested security section for fine-grained filesystem access control.
	// Mirrors Rust's security.filesystem configuration.
	Filesystem FilesystemSecurityConfig `json:"filesystem" toml:"filesystem" mapstructure:"filesystem"`
}

// IsWorkspaceConfined returns true if filesystem workspace_only is set.
func (s SecurityConfig) IsWorkspaceConfined() bool {
	return s.Filesystem.WorkspaceOnly
}

// RevenueConfig holds revenue settlement settings.
type RevenueConfig struct {
	// Enabled enables revenue settlement. (gates below)
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// TaxRate is revenue tax rate. (with `enabled`)
	TaxRate float64 `json:"tax_rate" toml:"tax_rate" mapstructure:"tax_rate"`
	// DestinationWallet is settlement wallet.
	DestinationWallet string `json:"destination_wallet" toml:"destination_wallet" mapstructure:"destination_wallet"`
}

// CircuitBreakerConfig holds circuit breaker settings.
type CircuitBreakerConfig struct {
	// Threshold is how many consecutive provider failures trip the breaker open.
	Threshold int `json:"threshold" toml:"threshold" mapstructure:"threshold"`
	// WindowSeconds is the rolling window over which failures are counted toward the threshold.
	WindowSeconds int `json:"window_seconds" toml:"window_seconds" mapstructure:"window_seconds"`
	// CooldownSeconds is the initial wait before an open breaker retries the provider.
	CooldownSeconds int `json:"cooldown_seconds" toml:"cooldown_seconds" mapstructure:"cooldown_seconds"`
	// MaxCooldownSeconds caps the backoff so a breaker cannot wait indefinitely before re-probing.
	MaxCooldownSeconds int `json:"max_cooldown_seconds" toml:"max_cooldown_seconds" mapstructure:"max_cooldown_seconds"`
}

// SelfFundingTaxConfig holds self-funding tax settings.
type SelfFundingTaxConfig struct {
	// Enabled turns on the self-funding tax that diverts a share of revenue.
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// Rate is the fraction of revenue diverted to the destination wallet (with enabled).
	Rate float64 `json:"rate" toml:"rate" mapstructure:"rate"`
	// DestinationWallet receives the diverted share (with enabled).
	DestinationWallet string `json:"destination_wallet" toml:"destination_wallet" mapstructure:"destination_wallet"`
}

// SelfFundingConfig holds self-funding settings.
type SelfFundingConfig struct {
	Tax SelfFundingTaxConfig `json:"tax" toml:"tax" mapstructure:"tax"`
}

// YieldConfig holds DeFi yield settings.
type YieldConfig struct {
	// Enabled enables DeFi yield.
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// Protocol is yield protocol.
	Protocol string `json:"protocol" toml:"protocol" mapstructure:"protocol"`
	// Chain is yield chain.
	Chain string `json:"chain" toml:"chain" mapstructure:"chain"`
	// MinDeposit is min deposit.
	MinDeposit float64 `json:"min_deposit" toml:"min_deposit" mapstructure:"min_deposit"`
	// WithdrawalThreshold is withdrawal threshold.
	WithdrawalThreshold float64 `json:"withdrawal_threshold" toml:"withdrawal_threshold" mapstructure:"withdrawal_threshold"`
	// ChainRPCURL is yield chain RPC.
	ChainRPCURL string `json:"chain_rpc_url" toml:"chain_rpc_url" mapstructure:"chain_rpc_url"`
	// PoolAddress is aave pool address.
	PoolAddress string `json:"pool_address" toml:"pool_address" mapstructure:"pool_address"`
	// USDCAddress is USDC contract.
	USDCAddress string `json:"usdc_address" toml:"usdc_address" mapstructure:"usdc_address"`
	// ATokenAddress is aToken contract.
	ATokenAddress string `json:"atoken_address" toml:"atoken_address" mapstructure:"atoken_address"`
}

// A2AConfig holds agent-to-agent protocol settings.
type A2AConfig struct {
	// Enabled is agent-to-agent protocol.
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// MaxMessageSize is max A2A message bytes.
	MaxMessageSize int `json:"max_message_size" toml:"max_message_size" mapstructure:"max_message_size"`
	// RateLimitPerPeer is per-peer rate limit.
	RateLimitPerPeer int `json:"rate_limit_per_peer" toml:"rate_limit_per_peer" mapstructure:"rate_limit_per_peer"`
	// SessionTimeoutSeconds is the A2A session timeout.
	SessionTimeoutSeconds int `json:"session_timeout_seconds" toml:"session_timeout_seconds" mapstructure:"session_timeout_seconds"`
	// RequireOnChainIdentity requires on-chain identity.
	RequireOnChainIdentity bool `json:"require_on_chain_identity" toml:"require_on_chain_identity" mapstructure:"require_on_chain_identity"`
	// NonceTTLSeconds is nonce TTL.
	NonceTTLSeconds int `json:"nonce_ttl_seconds" toml:"nonce_ttl_seconds" mapstructure:"nonce_ttl_seconds"`
}
