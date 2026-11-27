package core

import "time"

const (
	DefaultVoiceSTTBackend    = "openai"
	DefaultVoiceTTSBackend    = "openai"
	DefaultVoiceSTTModel      = "whisper-large-v3"
	DefaultVoiceSTTLocale     = "en-US"
	DefaultVoiceTTSModel      = "tts-1"
	DefaultVoiceTTSVoice      = "alloy"
	DefaultVoiceAPIBaseURL    = "https://api.openai.com/v1"
	DefaultVoiceSampleRate    = 16000
	DefaultVoiceMinConfidence = 0.0

	DefaultCameraProvider       = "runtime"
	DefaultCameraRequireConsent = true
	DefaultCameraMaxBytes       = 10 << 20
	DefaultCameraRetention      = CameraRetentionEphemeral

	CameraRetentionUnknown   = "unknown"
	CameraRetentionEphemeral = "ephemeral"
	CameraRetentionPersisted = "persisted"
	CameraRetentionRedacted  = "redacted"

	// Always-on listen loop defaults. Each is the zero-means-default value the
	// ListenConfig.Effective* accessors resolve to, so a bare [listen] enabled =
	// true is turnkey. The wake phrase is the shipped trigger; the sample rate and
	// mono channel mirror the capture defaults; the VAD thresholds gate 16 kHz mic
	// audio; the backoff is the idle wait between capture retries.
	DefaultListenWakePhrase          = "hey robot"
	DefaultListenSampleRate          = DefaultVoiceSampleRate
	DefaultListenChannels            = 1
	DefaultListenEnergyFloor         = 500
	DefaultListenMinZeroCrossings    = 5
	DefaultListenHangoverFrames      = 10
	DefaultListenRetryBackoffSeconds = 2

	DefaultBrowserBackend = "native_cdp"

	MailSecurityAuto     = "auto"
	MailSecurityTLS      = "tls"
	MailSecurityPlain    = "plain"
	MailSecurityStartTLS = "starttls"
)

// MultimodalConfig holds multimodal input settings.
type MultimodalConfig struct {
	// VisionEnabled enables vision input.
	VisionEnabled bool `json:"vision_enabled" toml:"vision_enabled" mapstructure:"vision_enabled"`
	// AudioEnabled enables audio input.
	AudioEnabled bool `json:"audio_enabled" toml:"audio_enabled" mapstructure:"audio_enabled"`
	// MaxImageSizeBytes is max image size.
	MaxImageSizeBytes int64 `json:"max_image_size_bytes" toml:"max_image_size_bytes" mapstructure:"max_image_size_bytes"`
	// MaxAudioSizeBytes is max audio size.
	MaxAudioSizeBytes int64 `json:"max_audio_size_bytes" toml:"max_audio_size_bytes" mapstructure:"max_audio_size_bytes"`
	// MaxVideoSizeBytes is max video size.
	MaxVideoSizeBytes int64 `json:"max_video_size_bytes" toml:"max_video_size_bytes" mapstructure:"max_video_size_bytes"`
	// MaxDocumentSizeBytes is max document size.
	MaxDocumentSizeBytes int64 `json:"max_document_size_bytes" toml:"max_document_size_bytes" mapstructure:"max_document_size_bytes"`
	// VisionModel is vision model. (with `vision`)
	VisionModel string `json:"vision_model" toml:"vision_model" mapstructure:"vision_model"`
	// TranscriptionModel is transcription model. (with `audio`)
	TranscriptionModel string `json:"transcription_model" toml:"transcription_model" mapstructure:"transcription_model"`
	// AutoTranscribeAudio is auto-transcribe audio. (with `audio`)
	AutoTranscribeAudio bool `json:"auto_transcribe_audio" toml:"auto_transcribe_audio" mapstructure:"auto_transcribe_audio"`
	// AutoDescribeImages is auto-describe images. (with `vision`)
	AutoDescribeImages bool `json:"auto_describe_images" toml:"auto_describe_images" mapstructure:"auto_describe_images"`
}

// CameraConfig holds permissioned runtime camera capture settings.
// Capture providers plug into the runtime camera service; connectors and
// dashboards only transport consented frames or requests.
type CameraConfig struct {
	// Enabled enables runtime camera capture.
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// DefaultProvider is capture provider.
	DefaultProvider string `json:"default_provider" toml:"default_provider" mapstructure:"default_provider"`
	// DefaultDeviceID is default camera device.
	DefaultDeviceID string `json:"default_device_id,omitempty" toml:"default_device_id" mapstructure:"default_device_id"`
	// RequireConsent requires consent per capture.
	RequireConsent bool `json:"require_consent" toml:"require_consent" mapstructure:"require_consent"`
	// MaxCaptureBytes is max capture size.
	MaxCaptureBytes int64 `json:"max_capture_bytes" toml:"max_capture_bytes" mapstructure:"max_capture_bytes"`
	// DefaultRetention is frame retention policy.
	DefaultRetention string `json:"default_retention" toml:"default_retention" mapstructure:"default_retention"`
	// FFmpegPath is ffmpeg binary. (empty resolves from PATH)
	FFmpegPath string `json:"ffmpeg_path,omitempty" toml:"ffmpeg_path" mapstructure:"ffmpeg_path"`
}

// SkillsConfig holds skill discovery and sandbox settings.
type SkillsConfig struct {
	// Directory is skills directory (tilde-expanded).
	Directory string `json:"directory" toml:"directory" mapstructure:"directory"`
	// WatchMode watches the skills dir for changes.
	WatchMode bool `json:"watch_mode" toml:"watch_mode" mapstructure:"watch_mode"`
	// ScriptTimeoutSeconds is per-script timeout.
	ScriptTimeoutSeconds int `json:"script_timeout_seconds" toml:"script_timeout_seconds" mapstructure:"script_timeout_seconds"`
	// ScriptMaxOutputBytes is max script stdout captured.
	ScriptMaxOutputBytes int `json:"script_max_output_bytes" toml:"script_max_output_bytes" mapstructure:"script_max_output_bytes"`
	// AllowedInterpreters is allowed script interpreters (WIRED).
	AllowedInterpreters []string `json:"allowed_interpreters" toml:"allowed_interpreters" mapstructure:"allowed_interpreters"`
	// SandboxEnv is sandbox script environment.
	SandboxEnv bool `json:"sandbox_env" toml:"sandbox_env" mapstructure:"sandbox_env"`
	// HotReload is hot-reload skills.
	HotReload bool `json:"hot_reload" toml:"hot_reload" mapstructure:"hot_reload"`
	// ScriptMaxMemoryBytes is per-script memory cap; overrides sandbox mem ceiling for scripts. (`ScriptSandboxConfig`)
	ScriptMaxMemoryBytes int64 `json:"script_max_memory_bytes" toml:"script_max_memory_bytes" mapstructure:"script_max_memory_bytes"`
	// WorkspaceDir is script workspace dir override.
	WorkspaceDir string `json:"workspace_dir,omitempty" toml:"workspace_dir" mapstructure:"workspace_dir"`
}

// LearningConfig holds pattern learning settings.
type LearningConfig struct {
	// Enabled is pattern learning.
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// MinSequenceLength is min sequence length to learn.
	MinSequenceLength int `json:"min_sequence_length" toml:"min_sequence_length" mapstructure:"min_sequence_length"`
	// MinSuccessRatio is min success ratio to promote.
	MinSuccessRatio float64 `json:"min_success_ratio" toml:"min_success_ratio" mapstructure:"min_success_ratio"`
	// PriorityBoostOnSuccess is priority boost on success.
	PriorityBoostOnSuccess int `json:"priority_boost_on_success" toml:"priority_boost_on_success" mapstructure:"priority_boost_on_success"`
	// PriorityDecayOnFailure is priority decay on failure (2:1 asymmetry).
	PriorityDecayOnFailure int `json:"priority_decay_on_failure" toml:"priority_decay_on_failure" mapstructure:"priority_decay_on_failure"`
	// MaxLearnedSkills is cap on learned skills.
	MaxLearnedSkills int `json:"max_learned_skills" toml:"max_learned_skills" mapstructure:"max_learned_skills"`
	// StaleProceduralDays is stale-procedural age.
	StaleProceduralDays int `json:"stale_procedural_days" toml:"stale_procedural_days" mapstructure:"stale_procedural_days"`
	// DeadSkillPriorityThreshold is priority below which a skill is dead.
	DeadSkillPriorityThreshold int `json:"dead_skill_priority_threshold" toml:"dead_skill_priority_threshold" mapstructure:"dead_skill_priority_threshold"`
}

// DigestConfig holds conversation digest settings.
type DigestConfig struct {
	// Enabled turns on conversation digests.
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// MinTurns is how many turns must accumulate before a digest is produced (with enabled).
	MinTurns int `json:"min_turns" toml:"min_turns" mapstructure:"min_turns"`
	// MaxTokens caps the size of a generated digest (with enabled).
	MaxTokens int `json:"max_tokens" toml:"max_tokens" mapstructure:"max_tokens"`
	// DecayHalfLifeDays is the half-life used to age older material out of a digest's weighting (with enabled).
	DecayHalfLifeDays float64 `json:"decay_half_life_days" toml:"decay_half_life_days" mapstructure:"decay_half_life_days"`
}

// CompactionConfig controls the runtime compaction engine wiring.
//
// The engine ALWAYS runs off the critical path and stores a per-session digest.
// UseDigest enables LIVE-turn consumption (default ON): the agent context builder
// (ContextBuilder.BuildRequest) reduces the older history to the proof-backed
// digest — every load-bearing token guaranteed preserved (compaction.Engine proof
// + self-repair) — keeping the recent tail verbatim, instead of the lossy
// SmartCompress fallback. When false, the context-assembly path is unchanged. The
// pre-release behavioral soak validates the live path (gate-on-resolution).
type CompactionConfig struct {
	// UseDigest compacts history into a rolling digest instead of dropping oldest turns.
	UseDigest bool `json:"use_digest" toml:"use_digest" mapstructure:"use_digest"`
}

// HeartbeatConfig holds heartbeat timing settings.
// Per-domain intervals allow different heartbeat cadences for each subsystem,
// matching the Rust reference's distributed loop architecture.
type HeartbeatConfig struct {
	// IntervalSeconds is base heartbeat interval.
	IntervalSeconds int `json:"interval_seconds" toml:"interval_seconds" mapstructure:"interval_seconds"`
	// TreasuryIntervalSeconds is treasury loop cadence.
	TreasuryIntervalSeconds int `json:"treasury_interval_seconds" toml:"treasury_interval_seconds" mapstructure:"treasury_interval_seconds"`
	// YieldIntervalSeconds is yield loop cadence.
	YieldIntervalSeconds int `json:"yield_interval_seconds" toml:"yield_interval_seconds" mapstructure:"yield_interval_seconds"`
	// MemoryIntervalSeconds is memory loop cadence.
	MemoryIntervalSeconds int `json:"memory_interval_seconds" toml:"memory_interval_seconds" mapstructure:"memory_interval_seconds"`
	// MaintenanceIntervalSeconds is maintenance loop cadence.
	MaintenanceIntervalSeconds int `json:"maintenance_interval_seconds" toml:"maintenance_interval_seconds" mapstructure:"maintenance_interval_seconds"`
	// SessionIntervalSeconds is session loop cadence.
	SessionIntervalSeconds int `json:"session_interval_seconds" toml:"session_interval_seconds" mapstructure:"session_interval_seconds"`
	// DiscoveryIntervalSeconds is discovery loop cadence.
	DiscoveryIntervalSeconds int `json:"discovery_interval_seconds" toml:"discovery_interval_seconds" mapstructure:"discovery_interval_seconds"`
}

// KnowledgeConfig holds knowledge base settings.
type KnowledgeConfig struct {
	// SourcesDir is the directory holding knowledge sources (tilde-expanded).
	SourcesDir string `json:"sources_dir" toml:"sources_dir" mapstructure:"sources_dir"`
	// Enabled turns on the knowledge-source ingestion subsystem.
	Enabled bool                   `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	Sources []KnowledgeSourceEntry `json:"sources" toml:"sources" mapstructure:"sources"`
}

// KnowledgeSourceEntry describes a single knowledge source.
type KnowledgeSourceEntry struct {
	// Name identifies this knowledge source.
	Name       string `json:"name" toml:"name" mapstructure:"name"`
	SourceType string `json:"source_type" toml:"source_type" mapstructure:"source_type"` // "file", "url", "directory"
	// Path is a local filesystem path to ingest. Mutually exclusive with url.
	Path string `json:"path,omitempty" toml:"path" mapstructure:"path"`
	// URL is a remote source to ingest. Mutually exclusive with path.
	URL string `json:"url,omitempty" toml:"url" mapstructure:"url"`
	// MaxChunks caps how many chunks this source contributes to the index.
	MaxChunks int `json:"max_chunks" toml:"max_chunks" mapstructure:"max_chunks"`
}

// WorkspaceCfg holds workspace indexing settings (distinct from SandboxCfg).
type WorkspaceCfg struct {
	// IndexingEnabled enables workspace indexing.
	IndexingEnabled bool `json:"indexing_enabled" toml:"indexing_enabled" mapstructure:"indexing_enabled"`
	// SoulVersioning versions the soul/identity. (no consumer found in scan (A-4))
	SoulVersioning bool `json:"soul_versioning" toml:"soul_versioning" mapstructure:"soul_versioning"`
	// IndexOnStart indexes the workspace on daemon start. (no consumer found in scan (A-4))
	IndexOnStart bool `json:"index_on_start" toml:"index_on_start" mapstructure:"index_on_start"`
	// WatchForChanges watches the workspace for changes. (no consumer found in scan (A-4))
	WatchForChanges bool `json:"watch_for_changes" toml:"watch_for_changes" mapstructure:"watch_for_changes"`
}

// ObsidianConfig holds Obsidian vault integration settings.
type ObsidianConfig struct {
	// VaultPath is Obsidian vault (tilde-expanded; auto-detected from workspace when enabled + empty). (auto-adds to `security.allowed_paths`)
	VaultPath string `json:"vault_path" toml:"vault_path" mapstructure:"vault_path"`
	// Enabled enables Obsidian integration. (triggers auto-detect)
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// AutoDetectPaths is extra vault-detection candidates. (with `enabled`)
	AutoDetectPaths []string `json:"auto_detect_paths" toml:"auto_detect_paths" mapstructure:"auto_detect_paths"`
	// SyncOnStart is sync on start. (with `enabled`)
	SyncOnStart bool `json:"sync_on_start" toml:"sync_on_start" mapstructure:"sync_on_start"`
	// AutoSyncIntervalSeconds is auto-sync interval. (with `enabled`)
	AutoSyncIntervalSeconds int `json:"auto_sync_interval_seconds" toml:"auto_sync_interval_seconds" mapstructure:"auto_sync_interval_seconds"`
}

// BrowserConfig holds headless browser / CDP settings.
type BrowserConfig struct {
	// Enabled opts the instance into the managed browser runtime: the native
	// web-actuation tools (browser_navigate/read_page/screenshot/click/type/evaluate)
	// and the /api/browser/* mutating routes light up only when this is true.
	// Default false — the runtime attaches to an operator-launched Chrome over CDP,
	// so it is opt-in rather than started on every daemon.
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// Mode is the CODE-ENFORCED web-actuation posture: "shadow" (plan-only: read/observe run, all
	// actuation is refused and staged — the DEFAULT), "assisted" (actuate, but the irreversible
	// action is gated for approval), or "autonomous" (actuate freely, still subject to [approvals]).
	// Empty or unknown FAIL-CLOSES to shadow — an unconfigured instance never auto-actuates.
	Mode string `json:"mode" toml:"mode" mapstructure:"mode"`
	// CDPPort is Chrome DevTools Protocol port. (with `enabled`)
	CDPPort int `json:"cdp_port" toml:"cdp_port" mapstructure:"cdp_port"`
	// TimeoutSeconds is browser op timeout. (with `enabled`)
	TimeoutSeconds int `json:"timeout_seconds" toml:"timeout_seconds" mapstructure:"timeout_seconds"`
	// ProfileDir is Chrome profile dir. (with `enabled`)
	ProfileDir string `json:"profile_dir,omitempty" toml:"profile_dir" mapstructure:"profile_dir"`
	// ExecutablePath is Chrome executable. (with `enabled`)
	ExecutablePath string `json:"executable_path,omitempty" toml:"executable_path" mapstructure:"executable_path"`
	// Backend is browser backend. (with `enabled`)
	Backend string `json:"backend" toml:"backend" mapstructure:"backend"`
	// CarbonylPath is Carbonyl binary path. (with `backend=carbonyl`)
	CarbonylPath string `json:"carbonyl_path,omitempty" toml:"carbonyl_path" mapstructure:"carbonyl_path"`
	// CarbonylArgs is Carbonyl args. (with `carbonyl`)
	CarbonylArgs string `json:"carbonyl_args,omitempty" toml:"carbonyl_args" mapstructure:"carbonyl_args"`
	// Headless is headless mode. (with `enabled`)
	Headless bool `json:"headless" toml:"headless" mapstructure:"headless"`
	// RequireObservedNavigation is the read-first navigation contract (default true): browser_navigate
	// refuses a URL the agent has not observed on a page it read — permitting a site's first entry and
	// any link it can see, but rejecting a fabricated deep URL — so a model that ignores the read-first
	// shaping cannot guess its way around the page. Set false to allow free-form navigation.
	RequireObservedNavigation bool `json:"require_observed_navigation" toml:"require_observed_navigation" mapstructure:"require_observed_navigation"`
	// ReceiptRetentionMaxCount bounds how many actuation-receipt screenshots (<workspace>/receipts)
	// are kept; the oldest beyond it are pruned. A receipt is the durable proof of an autonomous
	// real-world action, so the retention window IS the audit-evidence window — do not leave it an
	// undocumented ~4-day default an operator never chose. 0 uses DefaultReceiptRetentionMaxCount;
	// a negative value disables pruning (keep everything — the operator owns their disk).
	ReceiptRetentionMaxCount int `json:"receipt_retention_max_count" toml:"receipt_retention_max_count" mapstructure:"receipt_retention_max_count"`
}

const DefaultWebSearchURL = ""

// WebToolsConfig holds settings for the web_search, http_fetch, and ghola
// builtin tools. Public web discovery requires an explicitly configured JSON
// search API/gateway; consumer search-result pages are not a stable tool
// surface. Broader raw fetch/browser-like tools remain opt-in.
//
// GholaPath is the ghola binary name (looked up on PATH) or an absolute path;
// empty means "ghola".
type WebToolsConfig struct {
	// WebSearchEnabled enables `web_search` tool. (requires `web_search_url`)
	WebSearchEnabled bool `json:"web_search_enabled" toml:"web_search_enabled" mapstructure:"web_search_enabled"`
	// WebSearchURL is search gateway. (with enabled)
	WebSearchURL string `json:"web_search_url" toml:"web_search_url" mapstructure:"web_search_url"`
	// WebSearchAPIKey is search API key. (with url)
	WebSearchAPIKey string `json:"web_search_api_key,omitempty" toml:"web_search_api_key" mapstructure:"web_search_api_key"`
	// HTTPFetchEnabled enables `http_fetch` tool.
	HTTPFetchEnabled bool `json:"http_fetch_enabled" toml:"http_fetch_enabled" mapstructure:"http_fetch_enabled"`
	// GholaEnabled enables ghola tool. (with ghola_path)
	GholaEnabled bool `json:"ghola_enabled" toml:"ghola_enabled" mapstructure:"ghola_enabled"`
	// GholaPath is ghola binary. (with `ghola_enabled`)
	GholaPath string `json:"ghola_path,omitempty" toml:"ghola_path" mapstructure:"ghola_path"`
}

// PersonalityConfig holds personality file paths.
type PersonalityConfig struct {
	// OSPath is the agent's base personality file (tilde-expanded).
	OSPath string `json:"os_path" toml:"os_path" mapstructure:"os_path"`
	// FirmwarePath is the operator-authored behavioural rules file layered over the base personality (tilde-expanded).
	FirmwarePath string `json:"firmware_path" toml:"firmware_path" mapstructure:"firmware_path"`
	// OperatorPath is the operator-profile file describing who the agent works for (tilde-expanded).
	OperatorPath string `json:"operator_path" toml:"operator_path" mapstructure:"operator_path"`
}

// TierAdaptConfig holds adaptive tier settings for model tiering.
type TierAdaptConfig struct {
	// Enabled is adaptive model tiering.
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// T1StripSystem strips the system prompt on T1.
	T1StripSystem bool `json:"t1_strip_system" toml:"t1_strip_system" mapstructure:"t1_strip_system"`
	// T1CondenseTurns condenses turns on T1.
	T1CondenseTurns bool `json:"t1_condense_turns" toml:"t1_condense_turns" mapstructure:"t1_condense_turns"`
	// T2DefaultPreamble is t2 default preamble.
	T2DefaultPreamble string `json:"t2_default_preamble" toml:"t2_default_preamble" mapstructure:"t2_default_preamble"`
	// T3T4Passthrough is passthrough on T3/T4.
	T3T4Passthrough bool `json:"t3_t4_passthrough" toml:"t3_t4_passthrough" mapstructure:"t3_t4_passthrough"`
}

// TieredInferenceConfig holds confidence-based model escalation settings.
type TieredInferenceConfig struct {
	// Enabled turns on tiered inference, which starts on a cheaper tier and escalates when needed.
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// ConfidenceFloor is the confidence below which the turn escalates to a stronger tier (with enabled).
	ConfidenceFloor float64 `json:"confidence_floor" toml:"confidence_floor" mapstructure:"confidence_floor"`
	// EscalationLatencyBudgetMs bounds the extra latency an escalation may add (with enabled).
	EscalationLatencyBudgetMs int64 `json:"escalation_latency_budget_ms" toml:"escalation_latency_budget_ms" mapstructure:"escalation_latency_budget_ms"`
}

// RevenueSwapConfig holds revenue swap execution settings.
type RevenueSwapConfig struct {
	// TargetSymbol is the token symbol revenue is swapped into.
	TargetSymbol string `json:"target_symbol" toml:"target_symbol" mapstructure:"target_symbol"`
	// DefaultChain is the chain used when a swap does not name one.
	DefaultChain string                   `json:"default_chain" toml:"default_chain" mapstructure:"default_chain"`
	Chains       []RevenueSwapChainConfig `json:"chains" toml:"chains" mapstructure:"chains"`
}

// RevenueSwapChainConfig holds per-chain swap settings.
type RevenueSwapChainConfig struct {
	// Chain names the chain this swap route applies to.
	Chain string `json:"chain" toml:"chain" mapstructure:"chain"`
	// TargetContractAddress is the token contract revenue is swapped into on this chain.
	TargetContractAddress string `json:"target_contract_address" toml:"target_contract_address" mapstructure:"target_contract_address"`
	// SwapContractAddress is the swap/router contract used on this chain.
	SwapContractAddress string `json:"swap_contract_address,omitempty" toml:"swap_contract_address" mapstructure:"swap_contract_address"`
}

// UpdateConfig holds auto-update settings.
type UpdateConfig struct {
	// Enabled turns on automatic update checks.
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// CheckIntervalHours is how often an update check runs (with enabled).
	CheckIntervalHours int      `json:"check_interval_hours" toml:"check_interval_hours" mapstructure:"check_interval_hours"`
	Registries         []string `json:"registries,omitempty" toml:"registries" mapstructure:"registries"` // catalog sources; default: ["https://kopos.ai/registry"]
}

// DefaultRegistryURL is the official kopos registry.
const DefaultRegistryURL = "https://kopos.ai/registry"

// EffectiveRegistries returns the configured registries, or the default if none set.
func (c UpdateConfig) EffectiveRegistries() []string {
	if len(c.Registries) > 0 {
		return c.Registries
	}
	return []string{DefaultRegistryURL}
}

// DaemonConfig holds background daemon settings.
type DaemonConfig struct {
	// AutoRestart relaunches the daemon after an unexpected exit.
	AutoRestart bool `json:"auto_restart" toml:"auto_restart" mapstructure:"auto_restart"`
	// PIDFile is where the daemon writes its process id (tilde-expanded).
	PIDFile string `json:"pid_file" toml:"pid_file" mapstructure:"pid_file"`
}

// ContextConfig holds context window management settings.
type ContextConfig struct {
	// MaxTokens is context-window token ceiling.
	MaxTokens int `json:"max_tokens" toml:"max_tokens" mapstructure:"max_tokens"`
	// SoftTrimRatio is soft-trim trigger ratio.
	SoftTrimRatio float64 `json:"soft_trim_ratio" toml:"soft_trim_ratio" mapstructure:"soft_trim_ratio"`
	// HardClearRatio is hard-clear trigger ratio.
	HardClearRatio float64 `json:"hard_clear_ratio" toml:"hard_clear_ratio" mapstructure:"hard_clear_ratio"`
	// PreserveRecent is recent turns preserved on trim.
	PreserveRecent int `json:"preserve_recent" toml:"preserve_recent" mapstructure:"preserve_recent"`
	// CheckpointEnabled enables context checkpoints. (gates interval)
	CheckpointEnabled bool `json:"checkpoint_enabled" toml:"checkpoint_enabled" mapstructure:"checkpoint_enabled"`
	// CheckpointIntervalTurns is turns between checkpoints. (with `enabled`)
	CheckpointIntervalTurns int `json:"checkpoint_interval_turns" toml:"checkpoint_interval_turns" mapstructure:"checkpoint_interval_turns"`
}

// DeviceConfig holds device pairing settings.
type DeviceConfig struct {
	// PairingEnabled allows new devices to pair with this agent.
	PairingEnabled bool `json:"pairing_enabled" toml:"pairing_enabled" mapstructure:"pairing_enabled"`
}

// DiscoveryConfig holds network discovery settings.
type DiscoveryConfig struct {
	// MDNSEnabled advertises and discovers peers on the local network over mDNS.
	MDNSEnabled bool `json:"mdns_enabled" toml:"mdns_enabled" mapstructure:"mdns_enabled"`
}

// BackupsConfig holds backup settings.
type BackupsConfig struct {
	// Enabled enables backups.
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// RetentionDays is backup retention.
	RetentionDays int `json:"retention_days" toml:"retention_days" mapstructure:"retention_days"`
	// MaxCount is max backups kept.
	MaxCount int `json:"max_count" toml:"max_count" mapstructure:"max_count"`
	// Directory is backup directory.
	Directory string `json:"directory" toml:"directory" mapstructure:"directory"`
	// DatabaseSnapshotIntervalMinutes is DB snapshot cadence.
	DatabaseSnapshotIntervalMinutes int `json:"database_snapshot_interval_minutes" toml:"database_snapshot_interval_minutes" mapstructure:"database_snapshot_interval_minutes"`
	// IntegrityCheckIntervalMinutes is integrity-check cadence.
	IntegrityCheckIntervalMinutes int `json:"integrity_check_interval_minutes" toml:"integrity_check_interval_minutes" mapstructure:"integrity_check_interval_minutes"`
}

// RetentionConfig holds the lifetimes of the record classes whose retention is a COMPLIANCE
// call rather than a framework one: money, authority, and security trails.
//
// These were classified "user-decided lifetime" in the retention registry while having no dial
// and no prune -- keep-forever wearing a classification that claimed the user had chosen. These
// knobs make the claim true.
//
// Three classes, not one, because the registry's own recorded reasons describe different
// obligations: an accounting floor is not a forensics floor. Each is 0 = the class default.
//
// The framework EDUCATES and never forbids: a value below the class's advisory floor is HONORED
// and logs a warning explaining the consequence. Only 0 falls back to the default, so a
// misconfiguration cannot silently mean "delete the books".
type RetentionConfig struct {
	// FinancialDays bounds transactions, x402_payments, inference_costs, and service_requests
	// (the sole record of payments RECEIVED for a service the agent sold). Default
	// DefaultFinancialRetentionDays; shortening below FinancialRetentionAdvisoryFloorDays warns
	// (accounting/tax records typically must survive years).
	FinancialDays int `json:"financial_days" toml:"financial_days" mapstructure:"financial_days"`
	// AuditDays bounds the authority/accountability trails: rbac_audit_events, policy_decisions,
	// agency_decisions, approval_requests, consent_requests, and the app autonomy history, outcome and
	// shadow tables (app_action_*). Default
	// DefaultAuditRetentionDays. This is the Rule 14 record of what the agent did on its own
	// authority, so shortening it below the advisory floor warns.
	AuditDays int `json:"audit_days" toml:"audit_days" mapstructure:"audit_days"`
	// SecurityDays bounds abuse_events (security forensics). Default
	// DefaultSecurityRetentionDays; a short window warns because it shrinks the window in which
	// an incident can still be investigated.
	SecurityDays int `json:"security_days" toml:"security_days" mapstructure:"security_days"`
	// ScratchpadArchiveDays bounds how long expired task scratchpads are kept as forensic
	// documents (scratchpad_archive). Default DefaultScratchpadArchiveRetentionDays. Shortening it
	// shrinks the window in which a failed multi-stage run can still be root-caused from its own
	// recorded state.
	ScratchpadArchiveDays int `json:"scratchpad_archive_days" toml:"scratchpad_archive_days" mapstructure:"scratchpad_archive_days"`
}

// SessionsConfig holds conversation-session retention settings.
//
// Conversation history is the USER's data, so its lifetime is a dial they own rather
// than a framework constant: RetentionDays is deliberately separate from the mechanic's
// quarantine window (which reclaims framework junk on a much shorter clock). The
// framework educates on the consequence of shortening it; it never forbids a choice.
type SessionsConfig struct {
	// RetentionDays is how long a DORMANT conversation is kept before the reaper deletes
	// it and its turns/messages/telemetry. It applies only after a session has already
	// gone expired (7 dormant days), so an active conversation is never on this clock.
	// 0 = DefaultSessionRetentionDays; any value is floored at SessionRetentionMinDays so
	// a misconfigured value cannot wipe conversation history.
	RetentionDays int `json:"retention_days" toml:"retention_days" mapstructure:"retention_days"`
}

// MechanicConfig holds local repair and quarantine settings.
type MechanicConfig struct {
	// QuarantineRetentionDays is quarantine retention before reclaim.
	QuarantineRetentionDays int `json:"quarantine_retention_days" toml:"quarantine_retention_days" mapstructure:"quarantine_retention_days"`

	// Disk-reclaim retention counts. Each bounds how many artifacts of a class the
	// mechanic DISK domain keeps (newest-first); older ones are proposed for
	// reclaim. 0 means "use the code default" (Effective* below) so the knob is
	// config-driven, never a hardcoded literal in the domain.

	// DiskDBSnapshotRetentionCount is how many verified DB snapshots the disk domain keeps.
	// 0 uses the code default.
	DiskDBSnapshotRetentionCount int `json:"disk_db_snapshot_retention_count" toml:"disk_db_snapshot_retention_count" mapstructure:"disk_db_snapshot_retention_count"`
	// DiskCorruptForensicRetentionCount is corruption-forensic set keep count.
	DiskCorruptForensicRetentionCount int `json:"disk_corrupt_forensic_retention_count" toml:"disk_corrupt_forensic_retention_count" mapstructure:"disk_corrupt_forensic_retention_count"`
	// DiskRecoveryRetentionCount is recovery-snapshot dir keep count.
	DiskRecoveryRetentionCount int `json:"disk_recovery_retention_count" toml:"disk_recovery_retention_count" mapstructure:"disk_recovery_retention_count"`
	// DiskAdHocBackupRetentionCount is ad-hoc/hand-named backup keep count.
	DiskAdHocBackupRetentionCount int `json:"disk_adhoc_backup_retention_count" toml:"disk_adhoc_backup_retention_count" mapstructure:"disk_adhoc_backup_retention_count"`
	// DiskReclaimModelWeights grants the disk domain authority to delete orphaned model weights
	// (GGUF) during a WHOLESALE `mechanic repair`. Off by default, and deliberately so: a weight is
	// multiple gigabytes, recovering one means re-downloading it rather than undoing anything, and
	// deciding to remove a model is the operator's call rather than routine hygiene. With this off
	// the weights are still REPORTED as reclaimable and can still be removed by selecting them
	// explicitly, so the space stays visible and the operator keeps the choice.
	DiskReclaimModelWeights bool `json:"disk_reclaim_model_weights" toml:"disk_reclaim_model_weights" mapstructure:"disk_reclaim_model_weights"`
	// DiskCaptureStrayMaxAgeHours is how old a media-capture scratch directory in the
	// system temp area must be before it is treated as stranded and reclaimable. 0 uses
	// the code default.
	DiskCaptureStrayMaxAgeHours int `json:"disk_capture_stray_max_age_hours" toml:"disk_capture_stray_max_age_hours" mapstructure:"disk_capture_stray_max_age_hours"`
	// DiskOrphanProfileMinIdleHours is how long a managed browser profile must have gone untouched
	// before it can be proposed for reclaim as orphaned. 0 uses the code default.
	DiskOrphanProfileMinIdleHours int `json:"disk_orphan_profile_min_idle_hours" toml:"disk_orphan_profile_min_idle_hours" mapstructure:"disk_orphan_profile_min_idle_hours"`
}

// EffectiveDiskDBSnapshotRetentionCount resolves the verified-DB-snapshot keep
// count: the operator's value when set (>0), else the conservative default.
func (c MechanicConfig) EffectiveDiskDBSnapshotRetentionCount() int {
	if c.DiskDBSnapshotRetentionCount > 0 {
		return c.DiskDBSnapshotRetentionCount
	}
	return DefaultDiskDBSnapshotRetentionCount
}

// EffectiveDiskCorruptForensicRetentionCount resolves the kept corruption-forensic
// event-set count (newest N events retained as complete sets).
func (c MechanicConfig) EffectiveDiskCorruptForensicRetentionCount() int {
	if c.DiskCorruptForensicRetentionCount > 0 {
		return c.DiskCorruptForensicRetentionCount
	}
	return DefaultDiskCorruptForensicRetentionCount
}

// EffectiveDiskRecoveryRetentionCount resolves the kept recovery-snapshot dir count.
func (c MechanicConfig) EffectiveDiskRecoveryRetentionCount() int {
	if c.DiskRecoveryRetentionCount > 0 {
		return c.DiskRecoveryRetentionCount
	}
	return DefaultDiskRecoveryRetentionCount
}

// EffectiveDiskAdHocBackupRetentionCount resolves the kept count for unclassified
// hand-named backups (config-file siblings + ad-hoc backups/ entries).
func (c MechanicConfig) EffectiveDiskAdHocBackupRetentionCount() int {
	if c.DiskAdHocBackupRetentionCount > 0 {
		return c.DiskAdHocBackupRetentionCount
	}
	return DefaultDiskAdHocBackupRetentionCount
}

// EffectiveDiskCaptureStrayMaxAge resolves the age a media-capture scratch dir must
// reach before it counts as stranded: the operator's value when set (>0), else the
// code default.
func (c MechanicConfig) EffectiveDiskCaptureStrayMaxAge() time.Duration {
	if c.DiskCaptureStrayMaxAgeHours > 0 {
		return time.Duration(c.DiskCaptureStrayMaxAgeHours) * time.Hour
	}
	return DefaultCaptureStrayMaxAgeHours * time.Hour
}

// EffectiveDiskOrphanProfileMinIdle resolves how long a managed browser profile must have been
// untouched before it can be proposed for reclaim: the operator's value when set (>0), else the
// code default.
func (c MechanicConfig) EffectiveDiskOrphanProfileMinIdle() time.Duration {
	if c.DiskOrphanProfileMinIdleHours > 0 {
		return time.Duration(c.DiskOrphanProfileMinIdleHours) * time.Hour
	}
	return DefaultOrphanProfileMinIdleHours * time.Hour
}

// ContextBudgetConfig holds per-layer context budget settings.
type ContextBudgetConfig struct {
	// L0 is l0 tier token budget.
	L0 int `json:"l0" toml:"l0" mapstructure:"l0"`
	// L1 is l1 tier token budget.
	L1 int `json:"l1" toml:"l1" mapstructure:"l1"`
	// L2 is l2 tier token budget.
	L2 int `json:"l2" toml:"l2" mapstructure:"l2"`
	// L3 is l3 tier token budget.
	L3 int `json:"l3" toml:"l3" mapstructure:"l3"`
	// ChannelMinimum is minimum tier for channels.
	ChannelMinimum string `json:"channel_minimum" toml:"channel_minimum" mapstructure:"channel_minimum"`
	// SoulMaxContextPct is max fraction of context for soul/system prompt.
	SoulMaxContextPct float64 `json:"soul_max_context_pct" toml:"soul_max_context_pct" mapstructure:"soul_max_context_pct"`
	// SlowRouteBudget caps the TOTAL context budget on a slow local route (the bundled
	// chat host and other local providers), where uncached prefill dominates latency: a
	// generous ceiling that only bites when history is long, trimming deep history on
	// high-tier turns while leaving normal short conversations untouched. The system
	// prompt (soul cap) and memory are protected; history — selected last — absorbs the
	// cut. 0 = the code default (DefaultSlowRouteContextBudget); set higher to trim less
	// (more history) or lower to trim more (faster, less continuity).
	SlowRouteBudget int `json:"slow_route_budget,omitempty" toml:"slow_route_budget" mapstructure:"slow_route_budget"`
}

// DefaultSlowRouteContextBudget is the generous default ceiling ContextBudgetConfig.
// SlowRouteBudget resolves to when unset (0). Chosen so it only trims high-tier (L2/L3)
// turns carrying a long history — the pathological uncached-prefill case on a slow local
// route — while leaving typical turns (already at or below it) unaffected.
const DefaultSlowRouteContextBudget = 12288

// EffectiveSlowRouteBudget resolves the slow-local-route context ceiling: the operator's
// SlowRouteBudget when set (>0), else the generous default.
func (c ContextBudgetConfig) EffectiveSlowRouteBudget() int {
	if c.SlowRouteBudget > 0 {
		return c.SlowRouteBudget
	}
	return DefaultSlowRouteContextBudget
}

// BudgetForTier returns the token budget for a given tier (0=L0, 1=L1, 2=L2, 3=L3).
func (c ContextBudgetConfig) BudgetForTier(tier int) int {
	switch tier {
	case 0:
		return c.L0
	case 1:
		return c.L1
	case 2:
		return c.L2
	case 3:
		return c.L3
	default:
		return c.L1
	}
}

// SandboxCfg holds OS-level process confinement settings.
type SandboxCfg struct {
	// Enabled is OS-level process confinement. (gates applier)
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// MaxMemoryBytes is memory ceiling for confined children. (with `enabled`)
	MaxMemoryBytes int64 `json:"max_memory_bytes" toml:"max_memory_bytes" mapstructure:"max_memory_bytes"`
	// AllowedPaths is extra writable roots under confinement. (with `enabled`)
	AllowedPaths []string `json:"allowed_paths" toml:"allowed_paths" mapstructure:"allowed_paths"`
	// ConfineBash confines every agent bash command to its workspace, allowed paths and
	// allowed_paths above, with a private TMPDIR; bash refuses when confinement is unavailable.
	// Independent of `enabled`: bash text is model-written, so it is confined unless the operator
	// opts out. (default true)
	ConfineBash bool `json:"confine_bash" toml:"confine_bash" mapstructure:"confine_bash"`
	// ConfineScripts confines every plugin script: it may write only its plugin directory, a
	// private TMPDIR, skills.workspace_dir and allowed_paths; a script refuses to run when
	// confinement is unavailable. Independent of `enabled`: a plugin script is third-party code.
	// (default true)
	ConfineScripts bool `json:"confine_scripts" toml:"confine_scripts" mapstructure:"confine_scripts"`
}

// ClassifierConfig holds intent classification settings.
type ClassifierConfig struct {
	// Enabled turns on the intent classifier that routes a turn before the model runs.
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// ConfidenceThreshold is the classifier confidence below which its label is not acted on (with enabled).
	ConfidenceThreshold float64 `json:"confidence_threshold" toml:"confidence_threshold" mapstructure:"confidence_threshold"`
}

// PlannerConfig holds action planner settings.
type PlannerConfig struct {
	// Enabled turns on the multi-step planner.
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
}

// ThemesConfig holds theme marketplace settings.
type ThemesConfig struct {
	// CatalogURL is where the UI theme catalog is fetched from.
	CatalogURL string `json:"catalog_url" toml:"catalog_url" mapstructure:"catalog_url"`
}

// CORSConfig holds cross-origin request settings.
type CORSConfig struct {
	// AllowedOrigins lists the origins permitted to call the HTTP API from a browser. Empty allows none.
	AllowedOrigins []string `json:"allowed_origins" toml:"allowed_origins" mapstructure:"allowed_origins"`
	// MaxAgeSeconds is how long a browser may cache the CORS preflight response.
	MaxAgeSeconds int `json:"max_age_seconds" toml:"max_age_seconds" mapstructure:"max_age_seconds"`
}

// MatrixChannelConfig holds Matrix homeserver connection settings.
type MatrixChannelConfig struct {
	// Enabled turns the Matrix channel adapter on.
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// HomeserverURL is the Matrix homeserver the agent connects to.
	HomeserverURL string `json:"homeserver_url" toml:"homeserver_url" mapstructure:"homeserver_url"`
	// AccessTokenEnv names the environment variable holding the access token, for deployments
	// that inject it rather than storing it in config.
	AccessTokenEnv string `json:"access_token_env" toml:"access_token_env" mapstructure:"access_token_env"`
	// AccessToken is the Matrix access token when supplied directly in config. Prefer
	// access_token_env or the keystore over an in-config secret.
	AccessToken string `json:"access_token" toml:"access_token" mapstructure:"access_token"`
	// DeviceID identifies this client session to the homeserver; it scopes the E2EE device keys.
	DeviceID string `json:"device_id" toml:"device_id" mapstructure:"device_id"`
	// AllowedRooms restricts which room ids may reach the agent. Empty allows none.
	AllowedRooms []string `json:"allowed_rooms" toml:"allowed_rooms" mapstructure:"allowed_rooms"`
	// AutoJoin accepts room invitations automatically (subject to allowed_rooms).
	AutoJoin bool `json:"auto_join" toml:"auto_join" mapstructure:"auto_join"`
	// SyncTimeoutSeconds is the long-poll timeout for the Matrix sync loop.
	SyncTimeoutSeconds int `json:"sync_timeout_seconds" toml:"sync_timeout_seconds" mapstructure:"sync_timeout_seconds"`
	// E2EEEnabled turns on end-to-end encryption; requires a persistent device store.
	E2EEEnabled bool `json:"e2ee_enabled" toml:"e2ee_enabled" mapstructure:"e2ee_enabled"`
	// DeviceStorePath is where E2EE device/session keys persist across restarts (with e2ee_enabled).
	DeviceStorePath string `json:"device_store_path,omitempty" toml:"device_store_path" mapstructure:"device_store_path"`
	// DeviceDisplayName is the client name other Matrix users see for this device.
	DeviceDisplayName string `json:"device_display_name" toml:"device_display_name" mapstructure:"device_display_name"`
}

// FilesystemSecurityConfig holds fine-grained filesystem access control settings.
// Nested under SecurityConfig as the "filesystem" sub-section.
type FilesystemSecurityConfig struct {
	// ToolAllowedPaths are extra roots tools may read/write outside the workspace.
	ToolAllowedPaths []string `json:"tool_allowed_paths" toml:"tool_allowed_paths" mapstructure:"tool_allowed_paths"`
	// ScriptAllowedPaths are extra roots scripts may access; entries must be absolute (validateSecurityPaths).
	ScriptAllowedPaths []string `json:"script_allowed_paths" toml:"script_allowed_paths" mapstructure:"script_allowed_paths"`
	// WorkspaceOnly confines filesystem access to the agent workspace.
	WorkspaceOnly bool `json:"workspace_only" toml:"workspace_only" mapstructure:"workspace_only"`
	// DenyOnEmptyAllowlist makes an empty tool allowlist deny every path. Setting it false is fail-OPEN and is warned about at startup.
	DenyOnEmptyAllowlist bool `json:"deny_on_empty_allowlist" toml:"deny_on_empty_allowlist" mapstructure:"deny_on_empty_allowlist"`
}
