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
	"kopos/internal/appstate"
	"kopos/internal/core"
	"kopos/internal/db"
	"kopos/internal/errbus"
	"kopos/internal/llm"
)

// buildLLMService maps validated provider configs into llm.Provider values,
// wires the keystore into key resolution, builds the routing/policy-aware
// service, and warm-starts its trackers from DB history. (Boot phase 4.)
func buildLLMService(cfg *core.Config, store *db.Store, ks *core.Keystore, bgWorker *core.BackgroundWorker, errBus *errbus.ErrorBus) (*llm.Service, error) {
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
		// The MEASURED window of every route served by the bundled chat host. It is what the
		// dispatch guard refuses an oversized request against (KOP-201).
		BundledChatCtxSize: resolveChatTuning(cfg).CtxSize,
		Policies:           llm.EffectiveModelPolicies(context.Background(), store, cfg.Models.Policy),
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

// buildPolicyAndMemory constructs the policy engine, memory manager, and
// retriever from config. (Boot phase 6.)
func buildPolicyAndMemory(cfg *core.Config, store *db.Store) (*policy.Engine, *memory.Manager, *memory.Retriever) {
	policyCfg := policy.DefaultConfig()
	policyCfg.MaxTransferCents = int64(cfg.Treasury.PerPaymentCap * 100)
	policyCfg.RateLimitPerMinute = 30
	policyCfg.WorkspaceOnly = cfg.Security.IsWorkspaceConfined()
	policyCfg.AllowedPaths = cfg.Security.AllowedPaths
	policyCfg.BashConfined = cfg.Sandbox.ConfineBash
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
	// The daemon holds the vector index for its lifetime; DuckDB replays its own log at the next
	// open, and the index is a copy the row store can rebuild.
	retriever.SetVectorIndex(openVectorIndex(context.Background(), cfg, store))
	bootStep(6, bootSteps, "Policy engine + memory management ready")
	log.Info().Msg("[startup 6/12] policy engine + memory management ready")
	return policyEngine, memMgr, retriever
}

// buildSkillsAndPrompt loads the skill inventory and personality/operator/
// directive configs, then assembles the shared base prompt config. (Boot phase 7.)
//
// It also resolves the persona's tool surface (KOP-419) and returns it as the fourth
// value. This is the one boot site that has the kept app manifest, the loaded OS.toml
// and the registered tool names in scope, so the resolve belongs here and not in the
// pipeline, where it would run once per turn and could drift.
func buildSkillsAndPrompt(cfg *core.Config, store *db.Store, tools *agent.ToolRegistry, ks *core.Keystore) (*skillInventory, *skills.Matcher, agent.PromptConfig, personaSurface, error) {
	// Load skills through the live runtime inventory. File artifacts remain the
	// executable source of truth; DB rows provide governance and metadata.
	skillLoader := skills.NewLoader()
	skillMatcher := skills.NewMatcher(nil)
	skillInv := newSkillInventory(cfg, store, skillLoader, skillMatcher)
	skillInv.SetFeatureGate(activeFeatureGate(cfg, store))
	loadedSkills, err := skillInv.Reload(context.Background())
	if err != nil {
		return nil, nil, agent.PromptConfig{}, personaSurface{}, fmt.Errorf("skill inventory reload: %w", err)
	}

	// Load personality files from workspace.
	osCfg, err := core.LoadOsConfig(cfg.Agent.Workspace, "OS.toml")
	if err != nil {
		bootAdvisory("failed to load the OS personality file, so the agent is running with DEFAULT personality: "+err.Error(),
			func() { log.Warn().Err(err).Msg("failed to load OS personality, using defaults") })
		osCfg = core.DefaultOsConfig()
	}
	// A kept manifest that cannot be read fails boot: guessing a surface would hide it.
	toolScope, err := appstate.LoadInstalledToolScope(cfg)
	if err != nil {
		return nil, nil, agent.PromptConfig{}, personaSurface{}, fmt.Errorf("persona tool scope: %w", err)
	}
	persona := resolvePersonaSurface(toolScope, osCfg, tools)
	reportPersonaSurfaceAdvisories(persona)
	fwCfg, err := core.LoadFirmwareConfig(cfg.Agent.Workspace, "FIRMWARE.toml")
	if err != nil {
		bootAdvisory("failed to load FIRMWARE.toml, so the agent is running with DEFAULT firmware: "+err.Error(),
			func() { log.Warn().Err(err).Msg("failed to load firmware, using defaults") })
		fwCfg = core.DefaultFirmwareConfig()
	}
	if msg := core.FirmwareApprovalsAdvisory(cfg.Agent.Workspace, "FIRMWARE.toml"); msg != "" {
		bootAdvisory(msg, func() { log.Warn().Str("file", "FIRMWARE.toml").Msg(msg) })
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
		return nil, nil, agent.PromptConfig{}, personaSurface{}, err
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
	reportPersonaToolFreeze(persona)
	log.Info().
		Str("agent", cfg.Agent.Name).
		Int("skills", len(loadedSkills)).
		Bool("has_firmware", basePromptCfg.Firmware != "").
		Bool("has_personality", basePromptCfg.Personality != "").
		Bool("has_operator", basePromptCfg.Operator != "").
		Bool("has_directives", basePromptCfg.Directives != "").
		Int("persona_tools", len(persona.names)).
		Str("persona_tool_source", persona.source).
		Msg("[startup 7/12] skills loaded, personality configured")
	return skillInv, skillMatcher, basePromptCfg, persona, nil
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
	embedClient, embedTier := resolveBootEmbedder(cfg)
	switch {
	case embedClient.Starting():
		log.Info().Msg("bundled embedder starting; embedding callers wait for the sidecar to bind")
	case embedTier.Mode == llm.EmbedModeProvider:
		log.Info().Str("provider", embedTier.Provider).Str("model", embedTier.Model).Msg("embedding client configured")
	default:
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
	switch {
	case embedClient.Starting():
		bootDetail("provider", "bundled sidecar (starting)")
	case embedTier.Mode == llm.EmbedModeProvider:
		bootDetail("provider", embedTier.Provider)
	default:
		bootDetail("provider", "n-gram fallback (local)")
	}
	return embedClient, embedTier
}

// resolveBootEmbedder builds the boot-time embedding client. The bundled engine's
// sidecar starts later in boot, so probing it here always fails and bound the
// n-gram floor (KOP-404). For that engine the client starts unbound and waits for
// the sidecar instead; every other engine resolves and probes now.
func resolveBootEmbedder(cfg *core.Config) (*llm.EmbeddingClient, llm.EmbeddingTier) {
	if llm.EffectiveEmbeddingEngine(cfg) == llm.EngineBundled {
		return llm.NewStartingEmbeddingClient(), llm.EmbeddingTier{Mode: llm.EmbedModeFallback, Detail: "bundled embedder starting"}
	}
	// 30s tolerates a cold model-load on a local embedder's first request.
	return llm.BuildEmbedder(context.Background(), cfg, 30*time.Second)
}

// bundledChatBootProbeTimeout bounds the boot-time check for a sidecar on the chat port. Short on
// purpose: this runs on the daemon's startup path, and the answer for a disabled host is almost
// always "nothing there", which a connection-refused returns immediately.
const bundledChatBootProbeTimeout = 750 * time.Millisecond
