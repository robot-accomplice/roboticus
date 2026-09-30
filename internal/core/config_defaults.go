package core

import "path/filepath"

// DefaultAgencyMaxCandidateAttempts is the executed-attempt budget after which
// an agency candidate is parked (service gate) and its working-memory source
// is eligible for hygiene removal (repairAgencyChurnArtifacts).
const DefaultAgencyMaxCandidateAttempts = 5

// AgencyProactiveMemoryRecencyDays bounds how far back the executive-entry branch
// (unresolved_question/plan/stopping_criteria) of the proactive-memory candidate
// query looks. Without it the query surfaced raw backlog volume (production held
// 2829 unresolved_question rows, the agency-churn accretion class) every cadence
// tick instead of recent signal. Conservative default pending soak calibration
// (see roadmap item contradiction-detection-soak-calibration); the window trades
// proactive reach for noise suppression and should be re-derived against a tick
// soak rather than tuned by intuition.
const AgencyProactiveMemoryRecencyDays = 14

// AgencyProactiveMemoryImportanceFloor is the minimum importance an executive
// memory entry must carry to be surfaced as a proactive candidate, so a tick
// surfaces signal rather than every open question regardless of weight.
// Conservative default pending soak calibration (contradiction-detection-soak-calibration).
const AgencyProactiveMemoryImportanceFloor = 5

// AgencyMemoryCandidateLimit caps rows returned by a single proactive-memory
// query. Conservative default pending soak calibration
// (contradiction-detection-soak-calibration).
const AgencyMemoryCandidateLimit = 20

// AgencyMaxCandidatesPerCycle is the global cap on candidates considered per
// evaluation cycle across ALL providers, applied after aggregation. Without it
// three providers each returning their own limit could push ~60 candidates
// (mostly churn) into per-tick evaluation. The aggregate keeps the
// highest-ranked candidates (each provider emits its rows pre-ranked).
// Conservative default pending soak calibration
// (contradiction-detection-soak-calibration).
const AgencyMaxCandidatesPerCycle = 25

// AgencyDormantContactDays is the dormancy threshold: a relationship_memory
// entry whose last_interaction is older than this many days is eligible to be
// surfaced as a "consider reaching out" candidate. Below it the contact is
// recent and surfacing would be noise. Conservative default pending soak
// calibration (contradiction-detection-soak-calibration); the window trades
// proactive reach for noise suppression and should be re-derived against a tick
// soak rather than tuned by intuition.
const AgencyDormantContactDays = 30

// AgencyDormantContactMinInteractions is the minimum interaction_count a contact
// must have to be surfaced. It excludes never/barely-interacted entries (the
// table's UNIQUE entity_id default is interaction_count 1) so a one-off contact
// the operator never built a relationship with is not nagged about. Conservative
// default pending soak calibration (contradiction-detection-soak-calibration).
const AgencyDormantContactMinInteractions = 2

// AgencyDormantContactLimit caps rows returned by a single dormant-contacts
// query, mirroring AgencyMemoryCandidateLimit. Conservative default pending soak
// calibration (contradiction-detection-soak-calibration).
const AgencyDormantContactLimit = 20

// AgencyVaultMinTermLength is the minimum length a salient term extracted from an
// open loop must have to be used as a vault lexical-search query. It excludes
// stop-word-length fragments ("is", "to", "the") whose lexical match against a
// note's title/content would be noise rather than a real "this note relates to
// this loop" signal. Lexical matching only for now: ObsidianVault.SearchNotes is
// a substring title/content match, so a shorter term over-matches. Semantic
// ranking (threading the embedder, like the skills relevance gate) is a
// documented follow-up. Conservative default pending soak calibration
// (contradiction-detection-soak-calibration).
const AgencyVaultMinTermLength = 5

// AgencyVaultNotesPerLoop caps how many vault notes a single open loop may match,
// keeping the highest-quality matches (SearchNotes returns title-or-content hits;
// the provider ranks them so the strongest relation surfaces first). It bounds a
// broad loop term from flooding a tick with one note per loop-term cross product.
// Conservative default pending soak calibration
// (contradiction-detection-soak-calibration).
const AgencyVaultNotesPerLoop = 1

// AgencyVaultCandidateLimit caps the total vault-observe candidates a single
// provider pass emits across all open loops, mirroring AgencyMemoryCandidateLimit
// and AgencyDormantContactLimit. The per-cycle service cap
// (AgencyMaxCandidatesPerCycle) still applies on top across all providers.
// Conservative default pending soak calibration
// (contradiction-detection-soak-calibration).
const AgencyVaultCandidateLimit = 20

// DefaultConfig returns a Config with sensible defaults.
func DefaultConfig() Config {
	home := homeDir()
	dataDir := filepath.Join(home, ".kopos")

	return Config{
		Agent:         defaultAgentConfig(dataDir),
		Server:        defaultServerConfig(dataDir),
		Database:      DatabaseConfig{Path: filepath.Join(dataDir, "kopos.db")},
		Models:        defaultModelsConfig(),
		Providers:     make(map[string]ProviderConfig),
		ProvidersFile: filepath.Join(dataDir, "providers.toml"),
		Memory:        defaultMemoryConfig(),
		Cache:         CacheConfig{CompressionTargetRatio: 0.5},
		Treasury:      defaultTreasuryConfig(),
		Session:       SessionConfig{ScopeMode: "peer", TTLSeconds: 86400},
		Wallet:        defaultWalletConfig(dataDir),
		Plugins:       defaultPluginsConfig(dataDir),
		Apps:          defaultAppsConfig(),
		Security:      defaultSecurityConfig(),
		Skills:        defaultSkillsConfig(),
		// Same-origin only. "*" here, combined with APIKeyAuth treating any loopback RemoteAddr as
		// authorized when no key is set, let any website the operator had open drive the daemon.
		CORS:           CORSConfig{AllowedOrigins: []string{}, MaxAgeSeconds: 3600},
		Themes:         ThemesConfig{CatalogURL: "https://kopos.ai/registry/themes.json"},
		Approvals:      ApprovalsConfig{TimeoutSeconds: 300},
		Agency:         defaultAgencyConfig(),
		CircuitBreaker: CircuitBreakerConfig{Threshold: 3, WindowSeconds: 60, CooldownSeconds: 60, MaxCooldownSeconds: 900},
		SelfFunding:    SelfFundingConfig{Tax: SelfFundingTaxConfig{Enabled: false, Rate: 0.0}},
		Yield:          defaultYieldConfig(),
		A2A:            defaultA2AConfig(),
		Context:        defaultContextConfig(),
		Browser:        BrowserConfig{CDPPort: 9222, TimeoutSeconds: 30, Backend: DefaultBrowserBackend, Headless: true, RequireObservedNavigation: true},
		WebTools:       WebToolsConfig{WebSearchEnabled: false, WebSearchURL: DefaultWebSearchURL, HTTPFetchEnabled: false, GholaEnabled: false},
		Daemon:         DaemonConfig{AutoRestart: false},
		Update:         UpdateConfig{Enabled: true, CheckIntervalHours: 24},
		TierAdapt:      TierAdaptConfig{Enabled: false, T2DefaultPreamble: "Be concise and direct. Focus on accuracy.", T3T4Passthrough: true},
		Digest:         DigestConfig{Enabled: true, MinTurns: 3, MaxTokens: 512, DecayHalfLifeDays: 7.0},
		Compaction:     CompactionConfig{UseDigest: true}, // runtime digest consumption wired + tested; ON by default, validated by the pre-release behavioral soak

		Learning:   defaultLearningConfig(),
		Multimodal: defaultMultimodalConfig(),
		Voice:      defaultVoiceConfig(),
		Listen:     defaultListenConfig(),
		Camera:     defaultCameraConfig(),
		Knowledge:  KnowledgeConfig{Enabled: false},
		Workspace:  WorkspaceCfg{IndexingEnabled: false},
		Devices:    DeviceConfig{PairingEnabled: false},
		Discovery:  DiscoveryConfig{MDNSEnabled: false},
		Obsidian:   ObsidianConfig{Enabled: false},
		Backups:    defaultBackupsConfig(),
		Mechanic:   MechanicConfig{QuarantineRetentionDays: DefaultMechanicQuarantineRetentionDays},
		Sessions:   SessionsConfig{RetentionDays: DefaultSessionRetentionDays},
		Sandbox:    SandboxCfg{ConfineBash: true},
		Retention: RetentionConfig{
			FinancialDays:         DefaultFinancialRetentionDays,
			AuditDays:             DefaultAuditRetentionDays,
			SecurityDays:          DefaultSecurityRetentionDays,
			ScratchpadArchiveDays: DefaultScratchpadArchiveRetentionDays,
		},
		Heartbeat:     defaultHeartbeatConfig(),
		ContextBudget: defaultContextBudgetConfig(),
		ToolSearch:    defaultToolSearchConfig(),
	}
}

// defaultAgentConfig returns the default AgentConfig sub-struct.
func defaultAgentConfig(dataDir string) AgentConfig {
	return AgentConfig{
		Name:                        "kopos",
		ID:                          "kopos-default",
		Workspace:                   filepath.Join(dataDir, "workspace"),
		AutonomyMaxReactTurns:       0,  // 0 = auto -> DefaultMaxReactTurns
		AutonomyMaxTurnDurationSecs: 90, // Rust parity: 90s (was 300)
		LogLevel:                    "info",
		LogFormat:                   LogFormatConsole,
		DelegationEnabled:           true,
		DelegationMinComplexity:     0.35,
		DelegationMinUtilityMargin:  0.15, // Rust parity
		SpecialistRequiresApproval:  true, // Rust parity
		CompositionPolicy:           "propose",
		SkillCreationRigor:          "validate", // Rust parity: generate|validate|full
		OutputValidationPolicy:      "sample",   // Rust parity: strict|sample|off
		OutputValidationSampleRate:  0.1,        // Rust parity
		MaxOutputRetries:            2,          // Rust parity
		RetirementSuccessThreshold:  0.7,        // Rust parity
		RetirementMinDelegations:    10,         // Rust parity
		GroundingJudgeEnabled:       true,
		// The judge's per-call budget is deliberately NOT a knob: it is the budget of
		// the model the call lands on (pipeline.JudgeBudgetFromService ->
		// llm.Service.ModelCallTimeout). A constant here failed three times -- raised
		// 6s -> 15s in 2026-06-10, named an inference-storm driver in the 2026-06-26
		// RCA, and 6074ms-vs-6000ms on the 2026-08-10 gate turn -- because the call's
		// cost scales with the evidence it reads and a constant scales with nothing.
	}
}

// defaultServerConfig returns the default ServerConfig sub-struct.
func defaultServerConfig(dataDir string) ServerConfig {
	return ServerConfig{
		Port:                      DefaultServerPort,
		Bind:                      DefaultServerBind,
		LogDir:                    filepath.Join(dataDir, "logs"),
		CronMaxConcurrency:        8,
		LogMaxDays:                7,
		RateLimitRequests:         100,
		RateLimitWindowSecs:       60,
		PerIPRateLimitRequests:    300,
		PerActorRateLimitRequests: 200,
	}
}

// defaultModelsConfig returns the default ModelsConfig sub-struct.
func defaultModelsConfig() ModelsConfig {
	return ModelsConfig{
		Primary:         "claude-sonnet-4-20250514",
		Policy:          map[string]ModelPolicyConfig{},
		RoleEligibility: map[string]ModelRoleConfig{},
		Routing: RoutingConfig{
			Mode:                   "auto",
			ConfidenceThreshold:    0.9,
			EstimatedOutputTokens:  500,
			AccuracyFloor:          0.5,
			AccuracyMinObs:         5,
			LatencyBudgetFraction:  1.0,
			CostAware:              false,
			PerProviderTimeoutSecs: 30,
			MaxFallbackAttempts:    6,
			LocalFirst:             true,
		},
		TieredInference: TieredInferenceConfig{
			ConfidenceFloor:           0.6,
			EscalationLatencyBudgetMs: 3000,
		},
	}
}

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
		VectorIndexThreshold: 1000,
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
	}
}

// defaultTreasuryConfig returns the default TreasuryConfig sub-struct.
func defaultTreasuryConfig() TreasuryConfig {
	return TreasuryConfig{
		PerPaymentCap:        100.0,  // Rust parity: default_per_payment_cap() = 100.0
		HourlyTransferLimit:  500.0,  // Rust parity: default_hourly_limit() = 500.0
		DailyTransferLimit:   2000.0, // Rust parity: default_daily_limit() = 2000.0
		MinimumReserve:       5.0,    // Rust parity: default_min_reserve() = 5.0
		DailyInferenceBudget: 50.0,   // Rust parity: default_inference_budget() = 50.0
		DailyCap:             2000.0, // Go-unique alias — mirrors DailyTransferLimit
		TransferLimit:        500.0,  // Go-unique alias — mirrors HourlyTransferLimit
		RevenueSwap: RevenueSwapConfig{
			TargetSymbol: "USDC",
			DefaultChain: "ETH",
		},
	}
}

// defaultWalletConfig returns the default WalletConfig sub-struct.
func defaultWalletConfig(dataDir string) WalletConfig {
	return WalletConfig{
		Path:               filepath.Join(dataDir, "wallet.enc"),
		ChainID:            8453,
		RPCURL:             "https://mainnet.base.org",
		BalancePollSeconds: 60,
	}
}

// defaultPluginsConfig returns the default PluginsConfig sub-struct.
func defaultPluginsConfig(dataDir string) PluginsConfig {
	return PluginsConfig{
		Dir:               filepath.Join(dataDir, "plugins"),
		StrictPermissions: true,
		CatalogURL:        "https://kopos.ai/registry/plugins.json",
	}
}

// DefaultAppsSourceURL is the default source archive for installable app packages
// (the kopos-apps collection). Operators can override Apps.Source with another
// archive URL or a local checkout directory.
const DefaultAppsSourceURL = "https://github.com/Outrider-Labs/kopos-apps/archive/refs/heads/main.tar.gz"

// defaultAppsConfig returns the default AppsConfig sub-struct.
func defaultAppsConfig() AppsConfig {
	return AppsConfig{Source: DefaultAppsSourceURL}
}

// defaultSecurityConfig returns the default SecurityConfig sub-struct.
func defaultSecurityConfig() SecurityConfig {
	return SecurityConfig{
		AllowlistAuthority: "Peer",
		TrustedAuthority:   "Operator",
		// The HTTP API is the least-authenticated surface the product exposes: it cannot be
		// authenticated at all today (KOP-202 (#450)), it admits any loopback caller, and it is reachable
		// by anything on the network whenever server.bind is widened. Shipping it at Operator
		// gave the weakest surface the strongest authority, so a package postinstall script or a
		// compromised local process reached bash, config_set and wallet spend with no credential
		// and no approval. Peer keeps read and reasoning work intact while dangerous tools
		// require a surface that actually establishes who is asking -- the CLI, TUI and the
		// dashboard's control channel all resolve through AuthorityControlSurface and are
		// unaffected. An operator who wants the old behavior sets security.api_authority
		// explicitly; the default no longer decides it for them.
		APIAuthority: "Peer",
		Filesystem: FilesystemSecurityConfig{
			WorkspaceOnly:        true,
			DenyOnEmptyAllowlist: true,
		},
	}
}

// defaultSkillsConfig returns the default SkillsConfig sub-struct.
func defaultSkillsConfig() SkillsConfig {
	return SkillsConfig{
		WatchMode:            true,
		ScriptTimeoutSeconds: 30,
		ScriptMaxOutputBytes: 1 << 20, // 1 MiB
		AllowedInterpreters:  []string{"sh", "bash", "python3", "node", "ruby", "perl", "pwsh", "gosh"},
		SandboxEnv:           true,
		HotReload:            true,
		ScriptMaxMemoryBytes: 256 << 20, // 256 MiB
	}
}

// defaultAgencyConfig returns the default AgencyConfig sub-struct.
func defaultAgencyConfig() AgencyConfig {
	return AgencyConfig{
		Enabled:              false,
		AgencyLevel:          AgencyLevelDisabled,
		AutonomyLevel:        AutonomyLevelAlwaysAsk,
		CadenceMinutes:       360,
		MaxConcurrentTasks:   1,
		CloudTokenDailyLimit: 0,
		AllowedScopes:        []string{"scheduler", "tasks", "memory"},
		AllowedActionClasses: []string{"observe", "summarize", "diagnose"},
		NotificationPolicy:   AgencyNotificationSummaryOnly,
		// Park unresolvable candidates instead of re-investigating forever
		// (recorded 2026-06-11: a junk item burned one cloud call per
		// minute for days and accreted 23k audit rows).
		DecisionCooldownMinutes: 30,
		MaxCandidateAttempts:    DefaultAgencyMaxCandidateAttempts,
		AttemptWindowHours:      24,
		ParkRetryAfterHours:     168,
		// Route the low-complexity autonomous loop to a local model by default
		// (free), cloud as fallback — stops paying a cloud provider for every
		// observe/summarize/diagnose cadence tick. Scoped to autonomous turns only.
		PreferLocalModel: true,
	}
}

// defaultYieldConfig returns the default YieldConfig sub-struct.
func defaultYieldConfig() YieldConfig {
	return YieldConfig{
		Enabled:             false,
		Protocol:            "aave",
		Chain:               "base",
		MinDeposit:          50.0,
		WithdrawalThreshold: 30.0,
	}
}

// defaultA2AConfig returns the default A2AConfig sub-struct.
func defaultA2AConfig() A2AConfig {
	return A2AConfig{
		Enabled:                true,
		MaxMessageSize:         65536,
		RateLimitPerPeer:       10,
		SessionTimeoutSeconds:  3600,
		RequireOnChainIdentity: true,
		NonceTTLSeconds:        7200,
	}
}

// defaultContextConfig returns the default ContextConfig sub-struct.
func defaultContextConfig() ContextConfig {
	return ContextConfig{
		MaxTokens:               128000,
		SoftTrimRatio:           0.8,
		HardClearRatio:          0.95,
		PreserveRecent:          10,
		CheckpointEnabled:       false,
		CheckpointIntervalTurns: 10,
	}
}

// defaultLearningConfig returns the default LearningConfig sub-struct.
func defaultLearningConfig() LearningConfig {
	return LearningConfig{
		Enabled:                    true,
		MinSequenceLength:          3,
		MinSuccessRatio:            0.7,
		PriorityBoostOnSuccess:     5,
		PriorityDecayOnFailure:     10, // intentional 2:1 asymmetry with boost
		MaxLearnedSkills:           100,
		StaleProceduralDays:        30,
		DeadSkillPriorityThreshold: 0,
	}
}

// defaultMultimodalConfig returns the default MultimodalConfig sub-struct.
func defaultMultimodalConfig() MultimodalConfig {
	return MultimodalConfig{
		VisionEnabled:        false,
		AudioEnabled:         false,
		MaxImageSizeBytes:    10 << 20, // 10 MiB
		MaxAudioSizeBytes:    25 << 20, // 25 MiB
		MaxVideoSizeBytes:    50 << 20, // 50 MiB
		MaxDocumentSizeBytes: 50 << 20, // 50 MiB
	}
}

// defaultVoiceConfig returns the default VoiceRuntimeConfig sub-struct.
func defaultVoiceConfig() VoiceRuntimeConfig {
	return VoiceRuntimeConfig{
		Enabled:       false,
		STTBackend:    DefaultVoiceSTTBackend,
		TTSBackend:    DefaultVoiceTTSBackend,
		STTModel:      DefaultVoiceSTTModel,
		STTLocale:     DefaultVoiceSTTLocale,
		TTSModel:      DefaultVoiceTTSModel,
		TTSVoice:      DefaultVoiceTTSVoice,
		APIBaseURL:    DefaultVoiceAPIBaseURL,
		SampleRate:    DefaultVoiceSampleRate,
		MinConfidence: DefaultVoiceMinConfidence,
	}
}

// defaultListenConfig returns the default ListenConfig sub-struct. Off by
// default; the tuning fields are left zero so the Effective accessors resolve
// them to the shipped defaults, keeping one source of truth for each value.
func defaultListenConfig() ListenConfig {
	// Every field left zero so its Effective accessor is the ONE source of each default (WakePhrase
	// included: EffectiveWakePhrase resolves empty to DefaultListenWakePhrase). No second source.
	return ListenConfig{Enabled: false}
}

// defaultCameraConfig returns the default CameraConfig sub-struct.
func defaultCameraConfig() CameraConfig {
	return CameraConfig{
		Enabled:          false,
		DefaultProvider:  DefaultCameraProvider,
		RequireConsent:   DefaultCameraRequireConsent,
		MaxCaptureBytes:  DefaultCameraMaxBytes,
		DefaultRetention: DefaultCameraRetention,
	}
}

// defaultBackupsConfig returns the default BackupsConfig sub-struct.
func defaultBackupsConfig() BackupsConfig {
	return BackupsConfig{
		Enabled:                         true,
		RetentionDays:                   30,
		MaxCount:                        24,
		DatabaseSnapshotIntervalMinutes: 360,
		IntegrityCheckIntervalMinutes:   60,
	}
}

// defaultHeartbeatConfig returns the default HeartbeatConfig sub-struct.
func defaultHeartbeatConfig() HeartbeatConfig {
	return HeartbeatConfig{
		IntervalSeconds:            60,
		TreasuryIntervalSeconds:    300,
		YieldIntervalSeconds:       600,
		MemoryIntervalSeconds:      60,
		MaintenanceIntervalSeconds: 60,
		SessionIntervalSeconds:     60,
		DiscoveryIntervalSeconds:   300,
	}
}

// defaultContextBudgetConfig returns the default ContextBudgetConfig sub-struct.
func defaultContextBudgetConfig() ContextBudgetConfig {
	return ContextBudgetConfig{
		L0:                8000,
		L1:                8000,
		L2:                16000,
		L3:                32000,
		ChannelMinimum:    "L1",
		SoulMaxContextPct: 0.4,
	}
}

// LeanToolSearchTopK is the lean tool-search base size: the number of always-present
// tools exposed per turn by default. The model pulls more on demand (request_tools) rather
// than the framework pre-loading the catalog. It is the target the autonomic mechanic's
// tool-bloat repair proposes reducing an inflated tool_search.top_k back toward.
const LeanToolSearchTopK = 3

// defaultToolSearchConfig returns the default ToolSearchConfig sub-struct.
//
// Tool search defaults mirror Rust's hard-coded SearchConfig::default
// (top_k=15, token_budget=4000, mcp_penalty=0.05). AlwaysInclude is
// Go-native: it names tools that exist in Go's registry and are the
// functional analogue of Rust's always_include_operational_tools
// (the Rust implementation). See System 02
// Intentional Deviations for the mapping rationale.
func defaultToolSearchConfig() ToolSearchConfig {
	return ToolSearchConfig{
		// Lean 3-tool base (operator directive, shaping-over-guards): a trivial turn
		// shipped 9 full tool schemas (~20-30K tokens) every turn — the proven cross-box
		// responsiveness anchor (pp-dominated, linear in tool count). The base is now the
		// minimal always-present set; the model PULLS more via request_tools/get_tool_list
		// on demand (prompt.go:298 shaping) instead of the framework pre-loading the catalog.
		// TopK == the base size means base-only by default; raise tool_search.top_k in TOML
		// for a query-ranked opportunistic head. get_memory_stats/introspect/get_runtime_context
		// moved to the catalog (pullable), not dropped.
		TopK:        LeanToolSearchTopK,
		TokenBudget: 4000,
		AlwaysInclude: []string{
			"request_tools", // escape hatch: pull any catalog tool on demand
			"recall_memory", // memory access
			"get_tool_list", // discovery: search the full catalog by keyword, then pull
		},
	}
}
