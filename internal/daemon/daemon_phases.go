package daemon

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"kopos/internal/agent"
	"kopos/internal/agent/memory"
	"kopos/internal/agent/policy"
	"kopos/internal/agent/skills"
	agenttools "kopos/internal/agent/tools"
	"kopos/internal/core"
	"kopos/internal/db"
	"kopos/internal/llm"
	"kopos/internal/mail"
	"kopos/internal/mailruntime"
)

// buildLLMService maps validated provider configs into llm.Provider values,
// wires the keystore into key resolution, builds the routing/policy-aware
// service, and warm-starts its trackers from DB history. (Boot phase 4.)
func buildLLMService(cfg *core.Config, store *db.Store, ks *core.Keystore, bgWorker *core.BackgroundWorker, errBus *core.ErrorBus) (*llm.Service, error) {
	// The provider assembly lives in assembleChatProviders (mechanic_chat_route.go) behind an
	// injectable reachability probe, so the boot path itself is testable. It was not: the test that
	// shipped with the outage fix drove pruneUnreachableBundledChat, a parallel implementation used
	// only by the benchmark runtime, while claiming to pin the boot seam (KOP-99 (#333)).
	probeCtx, cancelProbe := context.WithTimeout(context.Background(), bundledChatBootProbeTimeout)
	providers, fallbacks := assembleChatProviders(cfg, func() bool { return bundledChatSidecarReachable(probeCtx) })
	cancelProbe()

	// The resolver this service authenticates through. It is passed on the ServiceConfig below so
	// the service carries its own (KOP-120 (#354)); InstallKeystoreResolver additionally sets it process-wide
	// for the paths that build providers outside a service. The nil/locked guard and the lookup
	// closure live in one place -- this was four sites each carrying its own copy, which is a race
	// on a credential path and four chances to diverge (KOP-107 (#341)).
	resolveKey := llm.KeystoreResolver(ks)
	if ks != nil && ks.IsUnlocked() {
		llm.InstallKeystoreResolver(ks)
		// Warn about fallback entries that reference a provider with no key in the
		// keystore: they will fail auth at request time and be silently skipped, so
		// the fallback chain is shorter than it looks (e.g. a fresh local-first
		// install whose default cloud fallbacks were never keyed). Guarded by an
		// unlocked keystore so a locked-keystore boot doesn't flag every cloud
		// provider. Keystore-only resolution matches NewClient exactly — no false
		// positives from an env-var the client wouldn't actually read.
		// bootAdvisory, NOT log.Warn: this runs inside core.SuppressLogging (daemon_init.go registers
		// it before this phase), so a log.Warn here is written into a disabled logger and delivered to
		// NOBODY -- the KOP-155 (#392) defect, reproduced in the warning that is KOP-65 (#298)'s entire fix.
		for _, name := range llm.KeylessFallbackProviders(providers, fallbacks) {
			provider := name
			bootAdvisory(fmt.Sprintf("configured fallback %q references a provider with no API key in the keystore; "+
				"it will fail auth and be skipped, so the fallback chain is shorter than it looks: add a key or "+
				"remove it from models.fallbacks", provider), func() {
				log.Warn().Str("provider", provider).Msg("configured fallback references a provider with no API key in the keystore; it will fail auth and be skipped; add a key or remove it from models.fallbacks")
			})
		}
	}

	llmSvc, err := llm.NewService(llm.ServiceConfig{
		KeyResolver: resolveKey,
		Providers:   providers,
		Primary:     cfg.Models.Primary,
		Fallbacks:   fallbacks,
		// Every service in the process spends against the SAME daily total, so each one carries
		// the ceiling. Auxiliary services have no operator channel, so they refuse rather than ask.
		DailyInferenceBudget: cfg.Treasury.DailyInferenceBudget,
		Policies:             llm.EffectiveModelPolicies(context.Background(), store, cfg.Models.Policy),
		Router: llm.RouterConfig{
			CostAware:             cfg.Models.Routing.CostAware,
			LocalFirst:            cfg.Models.Routing.LocalFirst,
			AccuracyFloor:         cfg.Models.Routing.AccuracyFloor,
			AccuracyMinObs:        cfg.Models.Routing.AccuracyMinObs,
			PerProviderTimeoutSec: cfg.Models.Routing.PerProviderTimeoutSecs,
			LatencyBudgetFraction: cfg.Models.Routing.LatencyBudgetFraction,
			Mode:                  cfg.Models.Routing.Mode,
			Primary:               cfg.Models.Primary,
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
	reportPinBanConflicts(cfg)
	log.Info().Str("primary", cfg.Models.Primary).Int("providers", len(providers)).Msg("[startup 4/12] LLM service ready")
	return llmSvc, nil
}

// emitBootAdvisory is the seam over bootAdvisory. The real one writes straight to
// stderr with theme escapes, which a test cannot read back, so the advisory this
// phase exists to produce would otherwise be unverifiable.
var emitBootAdvisory = bootAdvisory

// reportPinBanConflicts surfaces every model this config both routes to and bans.
//
// It reports beside the route it contradicts rather than failing the boot: both
// the pin and the ban are deliberate operator acts carrying recorded reasons, so
// the daemon cannot know which is stale, and refusing to start would punish the
// operator for a contradiction only they can resolve. Routing already survives
// this by falling through to the next eligible model, which is precisely why it
// must be announced: a silent fallthrough means the operator keeps believing the
// pinned model is serving their turns.
func reportPinBanConflicts(cfg *core.Config) {
	if cfg == nil {
		return
	}
	for _, c := range cfg.PinBanConflicts() {
		detail := fmt.Sprintf("%s is set as %s but is banned by policy (%s); routing will fall through to the next eligible model",
			c.Model, c.Role, c.State)
		if c.Reason != "" {
			// The operator's own recorded reason is what makes the conflict
			// answerable instead of a bare contradiction they must go and look up.
			detail += " -- recorded reason: " + c.Reason
		}
		conflict := c
		// bootAdvisory, NOT log.Warn: this phase runs inside core.SuppressLogging,
		// so a direct log.Warn here writes into a disabled logger and reaches nobody
		// (the KOP-155 (#392) defect). The advisory prints now and re-logs once logging is live.
		emitBootAdvisory(detail, func() {
			log.Warn().
				Str("model", conflict.Model).
				Str("role", conflict.Role).
				Str("state", conflict.State).
				Str("reason", conflict.Reason).
				Msg("configuration conflict: a routed model is banned by policy; routing falls through to the next eligible model")
		})
	}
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
	// database-repair routine as `kopos mechanic --repair`, online-safe on the
	// daemon's own connection.
	tools.Register(agenttools.NewMechanicRepairTool(store, cfg.Mechanic.QuarantineRetentionDays, cfg.Sessions.RetentionDays, &cfg.Memory.Retention))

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
		if emailCfg, err := mailruntime.ConfigFromCore(cfg.Channels.Email, ks); err == nil && emailCfg.IMAPHost != "" {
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

	// Camera capture: expose camera_capture only when the operator enables the runtime
	// camera and its provider is available. Gated so a disabled camera advertises no
	// tool, which is what makes "take a photo on user direction only" structural -- there
	// is no other capture path in the request loop.
	registerCameraTool(tools, buildCameraService(cfg.Camera))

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

// BuiltinToolNames returns the names registerBuiltinTools registers for cfg. It builds a throwaway
// registry through that same call and reads the names back, so this list and the real boot
// registration cannot drift. It needs no running daemon, which is why the CLI can use it to check
// tool names in an app manifest. nil store and keystore are safe here: tool constructors only keep
// them, and the registry is discarded without running anything.
func BuiltinToolNames(cfg *core.Config) []string {
	reg := agent.NewToolRegistry()
	registerBuiltinTools(reg, cfg, nil, nil)
	return reg.Names()
}

// ToolNameValidatorFromBuiltins returns a validator for tool names in an app manifest when no daemon
// is running (the CLI install path). A name passes when it is a builtin tool for cfg, or when it has
// the prefix of an MCP server that cfg declares.
//
// WHY the MCP exemption: an MCP tool name (mcp__<server>__<tool>) exists only after the server
// connects and lists its tools, which needs a running daemon. Rejecting those names here would
// break a legitimate install. The exemption is bounded to servers cfg names, so an arbitrary unknown
// name is still an error, and with no MCP servers in cfg there is no exemption at all. The
// running-daemon path validates against the live registry instead and has no exemption.
func ToolNameValidatorFromBuiltins(cfg *core.Config) func(string) error {
	builtin := map[string]bool{}
	for _, n := range BuiltinToolNames(cfg) {
		builtin[n] = true
	}
	var mcpPrefixes []string
	for _, srv := range cfg.MCP.Servers {
		if strings.TrimSpace(srv.Name) != "" {
			mcpPrefixes = append(mcpPrefixes, agenttools.MCPToolName(srv.Name, ""))
		}
	}
	return func(name string) error {
		if builtin[name] {
			return nil
		}
		for _, p := range mcpPrefixes {
			if strings.HasPrefix(name, p) && len(name) > len(p) {
				return nil
			}
		}
		return fmt.Errorf("not a builtin tool and not under a configured MCP server")
	}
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
	skillInv.SetFeatureGate(activeFeatureGate(cfg, store))
	loadedSkills, err := skillInv.Reload(context.Background())
	if err != nil {
		return nil, nil, agent.PromptConfig{}, fmt.Errorf("skill inventory reload: %w", err)
	}

	// Load personality files from workspace.
	osCfg, err := core.LoadOsConfig(cfg.Agent.Workspace, "OS.toml")
	if err != nil {
		bootAdvisory("failed to load the OS personality file, so the agent is running with DEFAULT personality: "+err.Error(),
			func() { log.Warn().Err(err).Msg("failed to load OS personality, using defaults") })
		osCfg = core.DefaultOsConfig()
	}
	fwCfg, err := core.LoadFirmwareConfig(cfg.Agent.Workspace, "FIRMWARE.toml")
	if err != nil {
		bootAdvisory("failed to load FIRMWARE.toml, so the agent is running with DEFAULT firmware: "+err.Error(),
			func() { log.Warn().Err(err).Msg("failed to load firmware, using defaults") })
		fwCfg = core.DefaultFirmwareConfig()
	}

	// Load optional OPERATOR.toml and DIRECTIVES.toml.
	opCfg, err := core.LoadOperatorConfig(cfg.Agent.Workspace, "OPERATOR.toml")
	if err != nil {
		bootAdvisory("failed to load the operator config, so the agent does not know who its operator is: "+err.Error(),
			func() { log.Warn().Err(err).Msg("failed to load operator config") })
		opCfg = core.DefaultOperatorConfig()
	}
	dirCfg, err := core.LoadDirectivesConfig(cfg.Agent.Workspace, "DIRECTIVES.toml")
	if err != nil {
		bootAdvisory("failed to load DIRECTIVES.toml, so the agent is running with DEFAULT directives: "+err.Error(),
			func() { log.Warn().Err(err).Msg("failed to load directives config") })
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
		bootAdvisory("embedder on n-gram fallback: behavioral correction is at lexical-floor strength; run `kopos models provision-embedder` for semantic-strength guards ("+embedTier.Detail+")",
			func() {
				log.Warn().Str("detail", embedTier.Detail).Msg("embedder on n-gram fallback: behavioral correction at lexical-floor strength; run `kopos models provision-embedder` for semantic-strength guards")
			})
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
