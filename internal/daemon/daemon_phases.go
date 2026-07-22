package daemon

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agent"
	"roboticus/internal/agent/memory"
	"roboticus/internal/agent/policy"
	"roboticus/internal/agent/skills"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/mail"
	"roboticus/internal/mailruntime"
)

// buildLLMService maps validated provider configs into llm.Provider values,
// wires the keystore into key resolution, builds the routing/policy-aware
// service, and warm-starts its trackers from DB history. (Boot phase 4.)
func buildLLMService(cfg *core.Config, store *db.Store, ks *core.Keystore, bgWorker *core.BackgroundWorker, errBus *core.ErrorBus) (*llm.Service, error) {
	// Single-source the config->routing-provider mapping (shared with the CLI
	// mechanic workspace judge). Registers the bundled local chat host as a routing
	// candidate when enabled; disabled-by-default, so a no-op for existing installs.
	providers, fallbacks := llm.ProvidersFromConfig(cfg)
	if _, enabled := llm.EffectiveChatHost(cfg); enabled {
		log.Info().Str("provider", llm.SidecarChatProviderName).Msg("bundled chat host registered as a local routing candidate")
	} else {
		// Even when the host is disabled, register its route as a LAST-RESORT candidate in
		// the ROUTER so it can be activated at runtime (RestartChatSidecar on install /
		// enable) without rebuilding the boot-time router. The sidecar isn't running, so
		// the route is down and the breaker skips it; appended last, it's only tried when
		// every configured route is exhausted — a never-enabled host pays no routing cost
		// in practice. (Kept out of the shared ProvidersFromConfig so the mechanic judge
		// doesn't pick up a disabled host.)
		// ...but ONLY when something is actually serving that port. The original reasoning here was
		// that "a never-enabled host pays no routing cost in practice" because the breaker skips a
		// down route. A live probe falsified it: on a config with an empty fallback chain, an
		// unpinned call (empty req.Model -- the grounding judge and other internal callers) reached
		// this route, the breaker opened on connection-refused, and EVERY message request 500'd
		// while the healthy configured primary was never tried for that call. A route to a host we
		// know is not running is not free; discovering it is down happens on the request path.
		//
		// This is the same guard pruneUnreachableBundledChat already applies in the benchmark
		// runtime, whose comment describes this exact failure ("registered but every prompt fails
		// with a raw connection refused"). The daemon simply never had it.
		//
		// The stated benefit is preserved where it can actually pay off: if a sidecar IS listening
		// while the flag is off (someone started one by hand, or an install just enabled it), the
		// route is still registered and usable without rebuilding the router.
		probeCtx, cancelProbe := context.WithTimeout(context.Background(), bundledChatBootProbeTimeout)
		listening := bundledChatSidecarReachable(probeCtx)
		cancelProbe()
		if listening {
			providers = append(providers, *llm.SidecarChatProvider(llm.SidecarPortFromEnv(llm.EnvChatSidecarPort, llm.DefaultChatSidecarPort)))
			// Name the last-resort route by the real floor model (e.g. Qwen2.5-1.5B-Instruct-Q4_K_M.gguf),
			// not the an opaque placeholder, so /status and /model report the actual model (#28).
			fallbacks = append(append([]string(nil), fallbacks...), llm.SidecarChatRoutingSpecForSpec(llm.BundledChatFloorSpec(cfg)))
		} else {
			log.Info().Str("provider", llm.SidecarChatProviderName).
				Msg("bundled chat host is disabled and nothing is serving its port; not registering it as a routing candidate (it would fail on the request path, not skip for free)")
		}
	}

	// Wire keystore into LLM key resolution.
	// NewClient handles the resolution cascade (explicit ref → conventional
	// name → env var); this closure is just the keystore lookup layer.
	if ks != nil && ks.IsUnlocked() {
		llm.KeyResolver = func(keystoreKey string) string {
			return ks.GetOrEmpty(keystoreKey)
		}
		// Warn about fallback entries that reference a provider with no key in the
		// keystore: they will fail auth at request time and be silently skipped, so
		// the fallback chain is shorter than it looks (e.g. a fresh local-first
		// install whose default cloud fallbacks were never keyed). Guarded by an
		// unlocked keystore so a locked-keystore boot doesn't flag every cloud
		// provider. Keystore-only resolution matches NewClient exactly — no false
		// positives from an env-var the client wouldn't actually read.
		for _, name := range llm.KeylessFallbackProviders(providers, fallbacks) {
			log.Warn().Str("provider", name).Msg("configured fallback references a provider with no API key in the keystore; it will fail auth and be skipped; add a key or remove it from models.fallbacks")
		}
	}

	llmSvc, err := llm.NewService(llm.ServiceConfig{
		Providers: providers,
		Primary:   cfg.Models.Primary,
		Fallbacks: fallbacks,
		Policies:  llm.EffectiveModelPolicies(context.Background(), store, cfg.Models.Policy),
		Router: llm.RouterConfig{
			CostAware:             cfg.Models.Routing.CostAware,
			LocalFirst:            cfg.Models.Routing.LocalFirst,
			AccuracyFloor:         cfg.Models.Routing.AccuracyFloor,
			AccuracyMinObs:        cfg.Models.Routing.AccuracyMinObs,
			PerProviderTimeoutSec: cfg.Models.Routing.PerProviderTimeoutSecs,
			LatencyBudgetFraction: cfg.Models.Routing.LatencyBudgetFraction,
		},
		RoleEligibility: func() map[string]llm.RoleEligibility {
			out := make(map[string]llm.RoleEligibility, len(cfg.Models.RoleEligibility))
			for model, eligibility := range cfg.Models.RoleEligibility {
				out[model] = llm.RoleEligibility{
					Orchestrator: eligibility.Orchestrator,
					Subagent:     eligibility.Subagent,
					Reason:       eligibility.Reason,
				}
			}
			return out
		}(),
		BGWorker:      bgWorker,
		ErrBus:        errBus,
		ToolBlocklist: cfg.Models.ToolBlocklist,
		ToolAllowlist: cfg.Models.ToolAllowlist,
		Multimodal:    cfg.Multimodal,
	}, store)
	if err != nil {
		return nil, fmt.Errorf("daemon: init LLM: %w", err)
	}

	// Warm-start quality and latency trackers from DB history.
	llmSvc.SeedStartup(context.Background(), store)
	bootStep(4, bootSteps, "LLM service ready")
	bootDetail("primary", cfg.Models.Primary)
	if len(cfg.Models.Fallback) > 0 {
		bootDetail("fallbacks", strings.Join(cfg.Models.Fallback, ", "))
	} else {
		bootDetail("fallbacks", "none")
	}
	log.Info().Str("primary", cfg.Models.Primary).Int("providers", len(providers)).Msg("[startup 4/12] LLM service ready")
	return llmSvc, nil
}

// registerBuiltinTools registers all builtin agent tools onto the registry
// (matching Rust's tool_registry setup): execution, filesystem, scheduling,
// introspection, memory, channel/subagent, data, and web tools. (Boot phase 5.)
func registerBuiltinTools(tools *agent.ToolRegistry, cfg *core.Config, store *db.Store, ks *core.Keystore) {
	// Register builtin tools (matching Rust's tool_registry setup).
	// Execution tools.
	tools.Register(&agenttools.EchoTool{})
	tools.Register(&agenttools.BashTool{})
	tools.Register(agenttools.NewScopedCLITool())

	// Filesystem tools.
	tools.Register(&agenttools.ReadFileTool{})
	tools.Register(&agenttools.WriteFileTool{})
	if cfg.Obsidian.Enabled && strings.TrimSpace(cfg.Obsidian.VaultPath) != "" {
		tools.Register(&agenttools.ObsidianWriteTool{VaultPath: cfg.Obsidian.VaultPath})
	}
	tools.Register(&agenttools.EditFileTool{})
	tools.Register(&agenttools.ListDirectoryTool{})
	tools.Register(&agenttools.SearchFilesTool{})
	tools.Register(&agenttools.GlobFilesTool{})
	tools.Register(&agenttools.ProjectInventoryTool{})

	// Scheduling.
	tools.Register(&agenttools.CronTool{})

	// Introspection tools.
	tools.Register(&agenttools.RuntimeContextTool{})
	tools.Register(&agenttools.MemoryStatsTool{})
	introspection := agenttools.NewIntrospectionTool(cfg.Agent.Name, "0.1.0", tools.Names)
	tools.Register(introspection)
	tools.Register(agenttools.NewIntrospectionAliasTool("introspection", introspection))
	tools.Register(&agenttools.RequestToolsTool{})
	tools.Register(&agenttools.GetToolListTool{})
	tools.Register(&agenttools.FetchAssetTool{})

	// Agent-invocable mechanic self-repair (user-directed): runs the same shared
	// database-repair routine as `roboticus mechanic --repair`, online-safe on the
	// daemon's own connection.
	tools.Register(agenttools.NewMechanicRepairTool(store, cfg.Mechanic.QuarantineRetentionDays, cfg.Sessions.RetentionDays))

	// Local-model concierge (grounded): recommend_local_model reports detected
	// hardware + the catalog so advice about which local model to run is grounded,
	// not guessed; set_local_model switches the bundled chat host to a catalog model
	// (user-directed) via the canonical validated config path.
	tools.Register(agenttools.NewRecommendLocalModelTool())
	tools.Register(agenttools.NewSetLocalModelTool(store))
	tools.Register(agenttools.NewConfigSetTool(store))

	// Memory tools.
	tools.Register(agenttools.NewMemoryRecallToolWithBatchMax(store, cfg.Memory.RecallBatchMax))
	tools.Register(agenttools.NewScratchpadTool(store))
	tools.Register(agenttools.NewGraphQueryTool(store))
	tools.Register(agenttools.NewWorkflowSearchTool(store))
	tools.Register(agenttools.NewPolicyIngestTool(store, cfg.Agent.Name))

	// Channel and subagent introspection.
	tools.Register(&agenttools.ChannelHealthTool{})
	// Read-only inbox summarize — only when IMAP email is configured. Uses the
	// same config resolution as the email channel adapter (ConfigFromCore), and
	// fetches with BODY.PEEK so summarizing never marks the user's mail seen.
	if cfg.Channels.Email != nil && cfg.Channels.Email.Enabled {
		if emailCfg, err := mailruntime.ConfigFromCore(cfg.Channels.Email, cfg.Security.Filesystem.DenyOnEmptyAllowlist, ks); err == nil && emailCfg.IMAPHost != "" {
			tools.Register(&agenttools.EmailInboxTool{Reader: mail.NewService(emailCfg)})
		}
	}
	tools.Register(&agenttools.SubagentStatusTool{})
	tools.Register(&agenttools.SubagentRosterTool{})
	tools.Register(&agenttools.AvailableSkillsTool{})
	tools.Register(agenttools.NewComposeSkillTool(core.SkillsDir(cfg)))
	tools.Register(&agenttools.ComposeSubagentTool{})
	tools.Register(&agenttools.OrchestrateSubagentsTool{})
	tools.Register(&agenttools.TaskStatusTool{})
	tools.Register(&agenttools.ListOpenTasksTool{})
	tools.Register(&agenttools.RetryTaskTool{})

	// Data tools (hippocampus).
	tools.Register(&agenttools.CreateTableTool{})
	tools.Register(&agenttools.QueryTableTool{})
	tools.Register(&agenttools.InsertRowTool{})
	tools.Register(&agenttools.AlterTableTool{})
	tools.Register(&agenttools.DropTableTool{})

	registerWebTools(tools, cfg.WebTools)

	// Native web actuation: expose the managed browser as six first-class tools when
	// the operator opts in. The browser runtime itself is injected per turn via the
	// ToolContext (constructed in phasePipeline); these tool structs are stateless.
	// Gated so a disabled runtime does not advertise tools that can only report
	// "unavailable".
	if cfg.Browser.Enabled {
		tools.Register(&agenttools.BrowserNavigateTool{})
		tools.Register(&agenttools.BrowserReadPageTool{})
		tools.Register(&agenttools.BrowserReadTextTool{})
		tools.Register(&agenttools.BrowserScreenshotTool{})
		tools.Register(&agenttools.BrowserClickTool{})
		tools.Register(&agenttools.BrowserTypeTool{})
		tools.Register(&agenttools.BrowserSetFileInputTool{})
		tools.Register(&agenttools.BrowserEvaluateTool{})
		tools.Register(&agenttools.BrowserTabsTool{})
		tools.Register(&agenttools.BrowserSwitchTabTool{})
		tools.Register(&agenttools.BrowserCloseTabTool{})
	}

	// Key-safety: register the operator's keystore values as scrub-literals so RedactSecrets removes any
	// that leak into (a) browser read/eval OUTPUT a page echoes back, and (b) TOOL-INPUT persisted to a
	// durable sink (state.db tool_calls, approval rows, diagnostics — the D2 redaction chokepoint). This
	// is where the operator's own identity/PII (name/DOB/address stored in the keystore) is scrubbed from
	// form-typed tool input before it persists (ABORT AD-8 / D2-source). Registered REGARDLESS of the
	// browser feature, because tool-input redaction is not browser-specific. Values are read from the
	// unlocked keystore at boot; harmless when nil.
	if ks != nil {
		// Same helper the runtime mutation sites call, so boot and runtime cannot drift.
		agenttools.RefreshRedactionFromKeystore(ks)
	}

	bootStep(5, bootSteps, "Identity resolved")
	bootDetail("name", cfg.Agent.Name)
	bootDetail("id", cfg.Agent.ID)
	bootDetail("tools", fmt.Sprintf("%d registered", len(tools.Names())))
	log.Info().Int("count", len(tools.Names())).Strs("tools", tools.Names()).Msg("[startup 5/12] identity resolved, tools registered")
}

// buildPolicyAndMemory constructs the policy engine, memory manager, and
// retriever from config. (Boot phase 6.)
func buildPolicyAndMemory(cfg *core.Config, store *db.Store) (*policy.Engine, *memory.Manager, *memory.Retriever) {
	policyCfg := policy.DefaultConfig()
	policyCfg.MaxTransferCents = int64(cfg.Treasury.PerPaymentCap * 100)
	policyCfg.RateLimitPerMinute = 30
	policyCfg.WorkspaceOnly = cfg.Security.IsWorkspaceConfined()
	policyCfg.AllowedPaths = cfg.Security.AllowedPaths
	// Per-role tool gating (v1.4.0 RBAC): the engine consults each turn's bound-user role
	// tool policy. Read-through the RBAC repo; a lookup error allows the tool (authority
	// gating still applies) rather than failing a whole turn on a policy-table hiccup.
	rbacRepo := db.NewRBACRepository(store)
	policyCfg.RoleToolPolicyLoader = func(role string) *core.RoleToolPolicy {
		p, err := rbacRepo.GetRoleToolPolicy(context.Background(), role)
		if err != nil {
			log.Warn().Err(err).Str("role", role).Msg("role tool policy lookup failed; allowing (authority gating still applies)")
			return nil
		}
		return p
	}
	policyEngine := policy.NewEngine(policyCfg)
	memMgr := memory.NewManager(memory.Config{
		TotalTokenBudget: 2048,
		Budgets: memory.TierBudget{
			Working:      cfg.Memory.WorkingBudget / 100.0,
			Episodic:     cfg.Memory.EpisodicBudget / 100.0,
			Semantic:     cfg.Memory.SemanticBudget / 100.0,
			Procedural:   cfg.Memory.ProceduralBudget / 100.0,
			Relationship: cfg.Memory.RelationshipBudget / 100.0,
		},
	}, store)
	retrievalCfg := memory.DefaultRetrievalConfig()
	retrievalCfg.HybridWeight = cfg.Memory.HybridWeightOverride
	retrievalCfg.EpisodicHalfLife = cfg.Memory.DecayHalfLifeDays
	retrievalCfg.Reranker.MinScore = cfg.Memory.RerankerMinScore
	retrievalCfg.Reranker.AuthorityBoost = cfg.Memory.RerankerAuthorityBoost
	retrievalCfg.Reranker.RecencyPenalty = cfg.Memory.RerankerRecencyPenalty
	retrievalCfg.Reranker.CollapseSpread = cfg.Memory.RerankerCollapseSpread
	retrievalCfg.LLMReranker.Enabled = cfg.Memory.LLMRerankerEnabled
	retrievalCfg.LLMReranker.MinCandidates = cfg.Memory.LLMRerankerMinCandidates
	retrievalCfg.LLMReranker.MaxCandidates = cfg.Memory.LLMRerankerMaxCandidates
	retrievalCfg.LLMReranker.KeepTop = cfg.Memory.LLMRerankerKeepTop
	retrievalCfg.LLMReranker.Model = effectiveLLMRerankerModel(cfg)
	retriever := memory.NewRetriever(retrievalCfg, memory.TierBudget{
		Working:      cfg.Memory.WorkingBudget / 100.0,
		Episodic:     cfg.Memory.EpisodicBudget / 100.0,
		Semantic:     cfg.Memory.SemanticBudget / 100.0,
		Procedural:   cfg.Memory.ProceduralBudget / 100.0,
		Relationship: cfg.Memory.RelationshipBudget / 100.0,
	}, store)
	bootStep(6, bootSteps, "Policy engine + memory management ready")
	log.Info().Msg("[startup 6/12] policy engine + memory management ready")
	return policyEngine, memMgr, retriever
}

// buildSkillsAndPrompt loads the skill inventory and personality/operator/
// directive configs, then assembles the shared base prompt config. (Boot phase 7.)
func buildSkillsAndPrompt(cfg *core.Config, store *db.Store, tools *agent.ToolRegistry, ks *core.Keystore) (*skillInventory, *skills.Matcher, agent.PromptConfig, error) {
	// Load skills through the live runtime inventory. File artifacts remain the
	// executable source of truth; DB rows provide governance and metadata.
	skillLoader := skills.NewLoader()
	skillMatcher := skills.NewMatcher(nil)
	skillInv := newSkillInventory(cfg, store, skillLoader, skillMatcher)
	loadedSkills, err := skillInv.Reload(context.Background())
	if err != nil {
		return nil, nil, agent.PromptConfig{}, fmt.Errorf("skill inventory reload: %w", err)
	}

	// Load personality files from workspace.
	osCfg, err := core.LoadOsConfig(cfg.Agent.Workspace, "OS.toml")
	if err != nil {
		log.Warn().Err(err).Msg("failed to load OS personality, using defaults")
		osCfg = core.DefaultOsConfig()
	}
	fwCfg, err := core.LoadFirmwareConfig(cfg.Agent.Workspace, "FIRMWARE.toml")
	if err != nil {
		log.Warn().Err(err).Msg("failed to load firmware, using defaults")
		fwCfg = core.DefaultFirmwareConfig()
	}

	// Load optional OPERATOR.toml and DIRECTIVES.toml.
	opCfg, err := core.LoadOperatorConfig(cfg.Agent.Workspace, "OPERATOR.toml")
	if err != nil {
		log.Warn().Err(err).Msg("failed to load operator config")
		opCfg = core.DefaultOperatorConfig()
	}
	dirCfg, err := core.LoadDirectivesConfig(cfg.Agent.Workspace, "DIRECTIVES.toml")
	if err != nil {
		log.Warn().Err(err).Msg("failed to load directives config")
		dirCfg = core.DefaultDirectivesConfig()
	}

	// Build shared prompt config with personality and workspace context.
	var skillNames []string
	for _, s := range loadedSkills {
		skillNames = append(skillNames, s.Name())
	}
	// Per-process random HMAC trust-boundary secret. Wrapped and verified within
	// the same run, so it needs no cross-restart stability — and randomness keeps
	// it unforgeable (the old identity-derived key was attacker-recomputable).
	boundaryKey, err := newBoundarySecret()
	if err != nil {
		return nil, nil, agent.PromptConfig{}, err
	}

	basePromptCfg := agent.PromptConfig{
		AgentName:        cfg.Agent.Name,
		Firmware:         core.FormatFirmwareRules(fwCfg),
		Personality:      core.FormatOsPersonality(osCfg),
		Operator:         core.FormatOperatorContext(opCfg),
		Directives:       core.FormatDirectives(dirCfg),
		Workspace:        cfg.Agent.Workspace,
		Skills:           skillNames,
		Model:            cfg.Models.Primary,
		ToolNames:        tools.Names(),
		ToolDescs:        tools.NamesWithDescriptions(),
		BoundaryKey:      boundaryKey,
		IdentityFields:   identityFieldCatalog(ks),
		CredentialFields: credentialFieldCatalog(ks),
	}
	if len(loadedSkills) > 0 {
		bootStep(7, bootSteps, "Skills loaded")
		if cfg.Skills.Directory != "" {
			bootDetail("dir", cfg.Skills.Directory)
		}
		bootDetail("count", fmt.Sprintf("%d", len(loadedSkills)))
	} else if cfg.Skills.Directory != "" {
		bootStepWarn(7, bootSteps, fmt.Sprintf("Skills directory not found: %s", cfg.Skills.Directory))
	} else {
		bootStep(7, bootSteps, "Skills (none configured)")
	}
	log.Info().
		Str("agent", cfg.Agent.Name).
		Int("skills", len(loadedSkills)).
		Bool("has_firmware", basePromptCfg.Firmware != "").
		Bool("has_personality", basePromptCfg.Personality != "").
		Bool("has_operator", basePromptCfg.Operator != "").
		Bool("has_directives", basePromptCfg.Directives != "").
		Msg("[startup 7/12] skills loaded, personality configured")
	return skillInv, skillMatcher, basePromptCfg, nil
}

// buildEmbeddings resolves and constructs the embedder (local-first, with an
// honest n-gram fallback), wires it into the memory manager and retriever, and
// registers session-summary promotion on archive. (Boot phase 9.)
func buildEmbeddings(cfg *core.Config, store *db.Store, llmSvc *llm.Service, memMgr *memory.Manager, retriever *memory.Retriever) (*llm.EmbeddingClient, llm.EmbeddingTier) {
	// Resolve, construct, and (for a local provider) reachability-probe the
	// embedder in one place so the wired client and the tier reported by
	// /status cannot drift. Selection is local-first: the offline, key-free
	// embedder is preferred over a cloud one. A local embedder that is
	// unreachable (or whose model is not pulled) honestly falls back to the
	// n-gram floor instead of claiming semantic strength.
	// 30s tolerates Ollama's cold model-load: the first /api/embed loads the
	// model into memory and can exceed a few seconds, so a tight probe would
	// falsely boot to the n-gram floor even with a working embedder.
	embedClient, embedTier := llm.BuildEmbedder(context.Background(), cfg, 30*time.Second)
	if embedTier.Mode == llm.EmbedModeProvider {
		log.Info().Str("provider", embedTier.Provider).Str("model", embedTier.Model).Msg("embedding client configured")
	} else {
		// Hard-warn at boot: behavioral correction is running at lexical-floor
		// strength, which the tier surfaces report as degraded. This is loud on
		// purpose so an operator notices instead of silently shipping weak guards.
		log.Warn().Str("detail", embedTier.Detail).Msg("embedder on n-gram fallback: behavioral correction at lexical-floor strength; run `roboticus models provision-embedder` for semantic-strength guards")
	}
	// Wire embedding client into the memory manager so that newly stored
	// episodic and semantic memories are embedded at ingestion time.
	memMgr.SetEmbeddingClient(embedClient)
	retriever.SetEmbeddingClient(embedClient)
	retriever.SetCompleter(llmSvc)
	// Wire session summary promotion: when a session is archived,
	// promote its top working memory entries to semantic memory.
	mgr := memMgr // capture for closure
	store.OnSessionArchived(func(ctx context.Context, sessionID string) {
		mgr.PromoteSessionSummary(ctx, sessionID)
	})
	bootStep(9, bootSteps, "Embeddings configured")
	if embedTier.Mode == llm.EmbedModeProvider {
		bootDetail("provider", embedTier.Provider)
	} else {
		bootDetail("provider", "n-gram fallback (local)")
	}
	return embedClient, embedTier
}

// bundledChatBootProbeTimeout bounds the boot-time check for a sidecar on the chat port. Short on
// purpose: this runs on the daemon's startup path, and the answer for a disabled host is almost
// always "nothing there", which a connection-refused returns immediately.
const bundledChatBootProbeTimeout = 750 * time.Millisecond
