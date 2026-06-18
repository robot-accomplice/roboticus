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
	var providers []llm.Provider
	for name, pc := range cfg.Providers {
		providers = append(providers, llm.Provider{
			Name:             name,
			URL:              pc.URL,
			Format:           llm.APIFormat(pc.Format),
			APIKeyRef:        pc.APIKeyRef,
			ChatPath:         pc.ChatPath,
			EmbeddingPath:    pc.EmbeddingPath,
			EmbeddingModel:   pc.EmbeddingModel,
			IsLocal:          pc.IsLocal,
			CostPerInputTok:  pc.CostPerInputToken,
			CostPerOutputTok: pc.CostPerOutputToken,
			AuthHeader:       pc.AuthHeader,
			ExtraHeaders:     pc.ExtraHeaders,
			TPMLimit:         pc.TPMLimit,
			RPMLimit:         pc.RPMLimit,
			TimeoutSecs:      pc.TimeoutSecs,
			Behavior: llm.ProviderBehavior{
				RequireReasoningContentForToolCalls: pc.Behavior.RequiresReasoningContentForToolCalls(),
				RejectImageContent:                  pc.Behavior.RejectsImageContent(),
				RejectRequiredToolChoice:            pc.Behavior.RejectsRequiredToolChoice(),
			},
		})
	}
	// Register the bundled chat host as a first-class LOCAL routing candidate when
	// it is enabled and a chat GGUF is configured. The router is built once here
	// and is immutable afterwards, so the provider must be present at build time
	// and its model appended to the fallback chain to be routable. The supervised
	// process starts later (subsystems); until it is healthy the loopback calls
	// fail and the circuit breaker skips the route — an unavailable local route,
	// never a fabricated response. Disabled-by-default: no-op for existing installs.
	fallbacks := cfg.Models.Fallback
	if _, enabled := llm.EffectiveChatHost(cfg); enabled {
		providers = append(providers, *llm.SidecarChatProvider(llm.DefaultChatSidecarPort))
		fallbacks = append(append([]string(nil), fallbacks...), llm.SidecarChatRoutingSpec())
		log.Info().Str("provider", llm.SidecarChatProviderName).Msg("bundled chat host registered as a local routing candidate")
	}

	// Wire keystore into LLM key resolution.
	// NewClient handles the resolution cascade (explicit ref → conventional
	// name → env var); this closure is just the keystore lookup layer.
	if ks != nil && ks.IsUnlocked() {
		llm.KeyResolver = func(keystoreKey string) string {
			return ks.GetOrEmpty(keystoreKey)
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

	// Agent-invocable mechanic self-repair (user-directed): runs the same shared
	// database-repair routine as `roboticus mechanic --repair`, online-safe on the
	// daemon's own connection.
	tools.Register(agenttools.NewMechanicRepairTool(store, cfg.Mechanic.QuarantineRetentionDays))

	// Local-model concierge (grounded): recommend_local_model reports detected
	// hardware + the catalog so advice about which local model to run is grounded,
	// not guessed; set_local_model switches the bundled chat host to a catalog model
	// (user-directed) via the canonical validated config path.
	tools.Register(agenttools.NewRecommendLocalModelTool())
	tools.Register(agenttools.NewSetLocalModelTool(store))

	// Memory tools.
	tools.Register(agenttools.NewMemoryRecallTool(store))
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
	retrievalCfg.LLMReranker.Model = strings.TrimSpace(cfg.Memory.LLMRerankerModel)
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
func buildSkillsAndPrompt(cfg *core.Config, store *db.Store, tools *agent.ToolRegistry) (*skillInventory, *skills.Matcher, agent.PromptConfig, error) {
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
		AgentName:   cfg.Agent.Name,
		Firmware:    core.FormatFirmwareRules(fwCfg),
		Personality: core.FormatOsPersonality(osCfg),
		Operator:    core.FormatOperatorContext(opCfg),
		Directives:  core.FormatDirectives(dirCfg),
		Workspace:   cfg.Agent.Workspace,
		Skills:      skillNames,
		Model:       cfg.Models.Primary,
		ToolNames:   tools.Names(),
		ToolDescs:   tools.NamesWithDescriptions(),
		BoundaryKey: boundaryKey,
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
		log.Warn().Str("detail", embedTier.Detail).Msg("embedder on n-gram fallback — behavioral correction at lexical-floor strength; run `roboticus models provision-embedder` for semantic-strength guards")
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
