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

	// CatalogDescMaxRunes bounds each unselected tool's description in the
	// prompt's Tool catalog section (0 = auto DefaultToolCatalogDescMaxRunes;
	// negative disables truncation). Compact 1-line entries cut ~2.4K-3.2K
	// tokens per cold prompt while keeping every tool discoverable via request_tools.
	CatalogDescMaxRunes int `json:"catalog_desc_max_runes,omitempty" toml:"catalog_desc_max_runes" mapstructure:"catalog_desc_max_runes"`
}

const (
	// DefaultToolCatalogDescMaxRunes is the default rune cap per unselected tool
	// description in the prompt's Tool catalog when catalog_desc_max_runes is 0.
	DefaultToolCatalogDescMaxRunes = 80
	// DefaultListDirectoryMaxEntries is the default entry cap for list_directory.
	DefaultListDirectoryMaxEntries = 60
	// DefaultReadFileMaxBytes is the default byte cap for unpaginated read_file.
	DefaultReadFileMaxBytes = 12288
)

// MCPConfig holds MCP (Model Context Protocol) server configuration.
type MCPConfig struct {
	Servers []MCPServerEntry `json:"servers" toml:"servers" mapstructure:"servers"`
}

// MCPServerEntry defines an MCP server to connect to.
type MCPServerEntry struct {
	// Name is the unique identifier for this MCP server; it keys the server's keystore entries.
	Name string `json:"name" toml:"name" mapstructure:"name"`
	// Transport is how the server is reached: "stdio" (launch a local process),
	// "streamable-http" (MCP 2025-11-25 HTTP transport), or "sse" (legacy HTTP SSE fallback).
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
	// ConnectTimeoutSeconds bounds how long an sse server may take to accept the connection, finish
	// TLS and send the response headers, for the event stream and for each post.
	// 0 = DefaultMCPConnectTimeoutSeconds.
	// The event stream itself stays open without a limit.
	ConnectTimeoutSeconds int `json:"connect_timeout_seconds,omitempty" toml:"connect_timeout_seconds" mapstructure:"connect_timeout_seconds"`
	// ParallelToolCalls lets the agent run this server's tools concurrently within one model response.
	// Off by default; set it only for a server that tolerates concurrent calls.
	ParallelToolCalls bool `json:"parallel_tool_calls,omitempty" toml:"parallel_tool_calls" mapstructure:"parallel_tool_calls"`
	// Trusted opts this server into honoring MCP tool annotations (readOnlyHint / destructiveHint)
	// when assigning default tool risk. Off by default: untrusted servers stay at RiskCaution.
	Trusted bool `json:"trusted,omitempty" toml:"trusted" mapstructure:"trusted"`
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
	// Enabled is abuse tracking.
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
}

// SchedulerConfig controls autonomous scheduled (cron) turn execution.
type SchedulerConfig struct {
	// MaxExecutionTurns caps ReAct iterations per scheduled cron run.
	// 0 = auto (DefaultSchedulerMaxExecutionTurns); negative uses agent.autonomy_max_react_turns.
	MaxExecutionTurns int `json:"max_execution_turns" toml:"max_execution_turns" mapstructure:"max_execution_turns"`
	// NoReasoning disables the thinking phase on scheduled cron turns to avoid
	// multi-thousand-token reasoning overhead on routine checks.
	NoReasoning bool `json:"no_reasoning" toml:"no_reasoning" mapstructure:"no_reasoning"`
}

// DefaultSchedulerMaxExecutionTurns is the default ReAct turn ceiling per cron run.
const DefaultSchedulerMaxExecutionTurns = 8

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

	// MaxReadOnlyExploration caps consecutive read-only exploration calls on direct execution
	// turns before the loop stops gathering and tells the model to act or answer.
	// 0 = auto (DefaultMaxReadOnlyExploration); negative disables the streak guard.
	MaxReadOnlyExploration int `json:"max_read_only_exploration" toml:"max_read_only_exploration" mapstructure:"max_read_only_exploration"`

	// ReadOnlyHardCap caps total read-only tool calls per turn across every intent before
	// suppression forces the model to conclude. 0 = auto (DefaultReadOnlyHardCapMultiplier *
	// effective max_read_only_exploration); negative disables the hard cap.
	ReadOnlyHardCap int `json:"read_only_hard_cap" toml:"read_only_hard_cap" mapstructure:"read_only_hard_cap"`

	// ToolResultContextTokens bounds what ONE tool result may inject into the model's context.
	// Overflow is parked on the task scratchpad and referenced, never silently dropped: an agent
	// that does not know content was withheld cannot ask for it and re-runs the tool instead.
	// 0 = auto (1/8 of the model's window, else DefaultToolResultContextTokens); negative disables
	// bounding entirely.
	ToolResultContextTokens int `json:"tool_result_context_tokens" toml:"tool_result_context_tokens" mapstructure:"tool_result_context_tokens"`
	// ListDirectoryMaxEntries caps entries returned by list_directory before adding a pagination hint.
	// 0 = auto (DefaultListDirectoryMaxEntries); negative disables the cap.
	ListDirectoryMaxEntries int `json:"list_directory_max_entries" toml:"list_directory_max_entries" mapstructure:"list_directory_max_entries"`
	// ReadFileMaxBytes caps bytes returned by an unpaginated read_file call before adding a pagination hint.
	// 0 = auto (DefaultReadFileMaxBytes); negative disables the cap.
	ReadFileMaxBytes int `json:"read_file_max_bytes" toml:"read_file_max_bytes" mapstructure:"read_file_max_bytes"`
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
	// DelegationEnabled enables subagent delegation.
	DelegationEnabled bool `json:"delegation_enabled" toml:"delegation_enabled" mapstructure:"delegation_enabled"`
	// CompositionPolicy is the multi-agent orchestration strategy (empty -> default).
	CompositionPolicy string `json:"composition_policy" toml:"composition_policy" mapstructure:"composition_policy"`
	// SkillCreationRigor is the rigor of the skill-creation pipeline (Rust parity; empty -> default).
	SkillCreationRigor string `json:"skill_creation_rigor" toml:"skill_creation_rigor" mapstructure:"skill_creation_rigor"`
	// OutputValidationPolicy is the output-validation policy (Rust parity; empty -> default).
	OutputValidationPolicy string `json:"output_validation_policy" toml:"output_validation_policy" mapstructure:"output_validation_policy"`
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
	// APIKey is the HTTP API bearer key. When set, every /api request must present it in
	// x-api-key or Authorization: Bearer; loopback alone is not enough. The dashboard page is
	// served to loopback only and carries a single-use /ws ticket, so the operator keeps the
	// dashboard without the key. CLI clients send it from --api-key or ROBOTICUS_API_KEY. A local
	// process can still load the dashboard and take its ticket: the key protects against
	// non-loopback callers. Unset, the API admits loopback callers only.
	APIKey string `json:"api_key" toml:"api_key" mapstructure:"api_key"`
	// LogMaxDays is log-file retention.
	LogMaxDays int `json:"log_max_days" toml:"log_max_days" mapstructure:"log_max_days"`
	// TrustedProxyCIDRs is proxies trusted for client-IP extraction.
	TrustedProxyCIDRs []string `json:"trusted_proxy_cidrs" toml:"trusted_proxy_cidrs" mapstructure:"trusted_proxy_cidrs"`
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
	// ToolWorkLedgerEntries is how many prior tool actions a rebuilt session replays to the model
	// as work already done. Only user/assistant/system messages are persisted, so without this a
	// session rebuilt after a suspend, restart, or approval has no record of what the agent
	// actually did and redoes it. 0 = auto (DefaultToolWorkLedgerEntries); negative disables the
	// ledger entirely.
	ToolWorkLedgerEntries int `json:"tool_work_ledger_entries" toml:"tool_work_ledger_entries" mapstructure:"tool_work_ledger_entries"`
}

// CacheConfig holds prompt-compression settings. The semantic response cache
// it once configured was removed in v1.1.1; the [cache] section name is kept
// so existing configs keep resolving their compression keys.
type CacheConfig struct {
	// PromptCompression enables prompt compression. (with target ratio)
	PromptCompression bool `json:"prompt_compression" toml:"prompt_compression" mapstructure:"prompt_compression"`
	// CompressionTargetRatio is target compression ratio. (with above)
	CompressionTargetRatio float64 `json:"compression_target_ratio" toml:"compression_target_ratio" mapstructure:"compression_target_ratio"`
	// PromptCaching enables provider prompt caching (e.g. Anthropic cache_control breakpoints). Default on.
	PromptCaching *bool `json:"prompt_caching,omitempty" toml:"prompt_caching" mapstructure:"prompt_caching"`
	// PromptCacheTTL selects the Anthropic prompt cache TTL: "5m", "1h", or "auto" (default: "auto").
	PromptCacheTTL string `json:"prompt_cache_ttl,omitempty" toml:"prompt_cache_ttl" mapstructure:"prompt_cache_ttl"`
}

// PromptCachingEnabled reports whether provider prompt caching is enabled (default true).
func (c CacheConfig) PromptCachingEnabled() bool {
	return c.PromptCaching == nil || *c.PromptCaching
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

// BudgetConfig controls how the daily LLM inference budget is partitioned across
// interactive vs background (cron/subagent) work and when an operator warning fires (KOP-320).
type BudgetConfig struct {
	// BackgroundShare is the fraction (0..1) of daily_inference_budget that cron and
	// subagent background work may consume. 0 disables the background split (uses full ceiling).
	BackgroundShare float64 `json:"background_share,omitempty" toml:"background_share" mapstructure:"background_share"`
	// WarnAt is the fraction (0..1) of daily_inference_budget at which one operator warning
	// is emitted per calendar day. 0 disables the warning threshold.
	WarnAt float64 `json:"warn_at,omitempty" toml:"warn_at" mapstructure:"warn_at"`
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
	// PaymentConfirmations is how many blocks must hold a service payment before the request
	// may enter payment_verified (the payment block counts as 1). Default 3. Verification also
	// needs RPCURL and USDCAddress; without them every payment is refused.
	PaymentConfirmations int `json:"payment_confirmations" toml:"payment_confirmations" mapstructure:"payment_confirmations"`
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
	// ScriptAllowedPaths is paths scripts may access.
	ScriptAllowedPaths []string `json:"script_allowed_paths" toml:"script_allowed_paths" mapstructure:"script_allowed_paths"`
	// ThreatCautionCeiling is authority cap when a message is judged "caution". Load-time heal converges invalid/legacy values to `External`.
	ThreatCautionCeiling string `json:"threat_caution_ceiling,omitempty" toml:"threat_caution_ceiling" mapstructure:"threat_caution_ceiling"`
	// AllowlistAuthority is authority granted to allowlisted peers. (healed + validated)
	AllowlistAuthority string `json:"allowlist_authority,omitempty" toml:"allowlist_authority" mapstructure:"allowlist_authority"`
	// TrustedAuthority is authority granted via trusted-sender grant. (healed + validated)
	TrustedAuthority string `json:"trusted_authority,omitempty" toml:"trusted_authority" mapstructure:"trusted_authority"`
	// APIAuthority is authority granted to API/dashboard actors. (healed + validated)
	APIAuthority string `json:"api_authority,omitempty" toml:"api_authority" mapstructure:"api_authority"`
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

// CircuitBreakerConfig holds circuit breaker settings.
type CircuitBreakerConfig struct {
	// Threshold is how many consecutive provider failures trip the breaker open.
	Threshold int `json:"threshold" toml:"threshold" mapstructure:"threshold"`
	// WindowSeconds is the rolling window over which failures are counted toward the threshold.
	WindowSeconds int `json:"window_seconds" toml:"window_seconds" mapstructure:"window_seconds"`
}

// A2APeerConfig declares one trusted Roboticus peer instance for multi-instance teaming.
type A2APeerConfig struct {
	// Name is the unique handle for this peer (e.g. "arrakis", "mac").
	Name string `json:"name" toml:"name" mapstructure:"name"`
	// URL is the peer's base HTTP(S) URL (e.g. "http://100.101.202.3:18790").
	URL string `json:"url" toml:"url" mapstructure:"url"`
	// Token is the shared bearer secret for authenticating with this peer (supports "env:VAR").
	Token string `json:"token,omitempty" toml:"token,omitempty" mapstructure:"token"`
	// Capabilities restricts which teaming capabilities this peer may invoke
	// ("status", "delegate", "memory_query", "memory_share", "artifact_transfer").
	// Empty defaults to all five capabilities.
	Capabilities []string `json:"capabilities,omitempty" toml:"capabilities,omitempty" mapstructure:"capabilities"`
	// AuthorityCeiling caps the authority level granted to incoming requests from this peer
	// ("peer" default, or "operator" for trusted operator-owned hosts).
	AuthorityCeiling string `json:"authority_ceiling,omitempty" toml:"authority_ceiling,omitempty" mapstructure:"authority_ceiling"`
	// TimeoutSeconds overrides a2a.request_timeout_seconds for calls to this peer (0 = default).
	TimeoutSeconds int `json:"timeout_seconds,omitempty" toml:"timeout_seconds,omitempty" mapstructure:"timeout_seconds"`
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
	// NonceTTLSeconds is nonce TTL.
	NonceTTLSeconds int `json:"nonce_ttl_seconds" toml:"nonce_ttl_seconds" mapstructure:"nonce_ttl_seconds"`
	// RequestTimeoutSeconds is the default HTTP timeout for outbound A2A peer requests.
	RequestTimeoutSeconds int `json:"request_timeout_seconds,omitempty" toml:"request_timeout_seconds,omitempty" mapstructure:"request_timeout_seconds"`
	// MaxArtifactBytes bounds the maximum artifact payload accepted over A2A (default 10 MiB).
	MaxArtifactBytes int `json:"max_artifact_bytes,omitempty" toml:"max_artifact_bytes,omitempty" mapstructure:"max_artifact_bytes"`
	// DelegatePollIntervalMs is the polling interval when waiting on an async peer delegation.
	DelegatePollIntervalMs int `json:"delegate_poll_interval_ms,omitempty" toml:"delegate_poll_interval_ms,omitempty" mapstructure:"delegate_poll_interval_ms"`
	// DelegateMaxWaitSeconds caps how long delegate_to_peer waits when wait=true.
	DelegateMaxWaitSeconds int `json:"delegate_max_wait_seconds,omitempty" toml:"delegate_max_wait_seconds,omitempty" mapstructure:"delegate_max_wait_seconds"`
	// Peers lists trusted Roboticus peer instances for multi-instance teaming.
	Peers []A2APeerConfig `json:"peers,omitempty" toml:"peers,omitempty" mapstructure:"peers"`
}

// TurnEnvelope is the size of one kind of turn envelope: the context budget in tokens and the
// tool cap (0 = no cap). In config, 0 for a key means its default.
type TurnEnvelope struct {
	// ContextBudget is the context budget of the envelope in tokens. 0 = the default of its kind.
	ContextBudget int `json:"context_budget" toml:"context_budget" mapstructure:"context_budget"`
	// MaxTools is the tool cap of the envelope (0 in the defaults = no cap). 0 = the default of its kind.
	MaxTools int `json:"max_tools" toml:"max_tools" mapstructure:"max_tools"`
}

// TurnEnvelopesConfig sizes each kind of turn envelope ([turn_envelopes.<kind>]). The turn policy
// decides which kind a turn gets; these keys decide how large it is.
type TurnEnvelopesConfig struct {
	// Heavy: complex, code and multi-step task turns.
	Heavy TurnEnvelope `json:"heavy" toml:"heavy" mapstructure:"heavy"`
	// Standard: a normal turn later in a session.
	Standard TurnEnvelope `json:"standard" toml:"standard" mapstructure:"standard"`
	// StandardEarly: a normal turn in the first EarlySessionTurns turns of a session.
	StandardEarly TurnEnvelope `json:"standard_early" toml:"standard_early" mapstructure:"standard_early"`
	// EarlySessionTurns is how many turns count as early. 0 = auto (DefaultEarlySessionTurns).
	EarlySessionTurns int `json:"early_session_turns" toml:"early_session_turns" mapstructure:"early_session_turns"`
	// Widened: a light envelope widened after its first pass proved too small.
	Widened TurnEnvelope `json:"widened" toml:"widened" mapstructure:"widened"`
	// Conversational: a simple conversational turn.
	Conversational TurnEnvelope `json:"conversational" toml:"conversational" mapstructure:"conversational"`
	// ContextSetting: a turn that only gives context.
	ContextSetting TurnEnvelope `json:"context_setting" toml:"context_setting" mapstructure:"context_setting"`
	// Inspection: a turn that reads files.
	Inspection TurnEnvelope `json:"inspection" toml:"inspection" mapstructure:"inspection"`
	// Delegation: a turn that hands work to a subagent.
	Delegation TurnEnvelope `json:"delegation" toml:"delegation" mapstructure:"delegation"`
	// AnalysisAuthoring: a turn that writes an analysis from sources.
	AnalysisAuthoring TurnEnvelope `json:"analysis_authoring" toml:"analysis_authoring" mapstructure:"analysis_authoring"`
	// WebRead: a turn that reads the web.
	WebRead TurnEnvelope `json:"web_read" toml:"web_read" mapstructure:"web_read"`
	// MemoryAction: a turn that acts on memory.
	MemoryAction TurnEnvelope `json:"memory_action" toml:"memory_action" mapstructure:"memory_action"`
	// SourceCode: a task on source code.
	SourceCode TurnEnvelope `json:"source_code" toml:"source_code" mapstructure:"source_code"`
	// Scheduling: a turn that schedules.
	Scheduling TurnEnvelope `json:"scheduling" toml:"scheduling" mapstructure:"scheduling"`
	// ArtifactWrite: a turn that writes a named file.
	ArtifactWrite TurnEnvelope `json:"artifact_write" toml:"artifact_write" mapstructure:"artifact_write"`
	// DirectExecution: a simple task the model does directly.
	DirectExecution TurnEnvelope `json:"direct_execution" toml:"direct_execution" mapstructure:"direct_execution"`
}
