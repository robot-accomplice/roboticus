package daemon

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog/log"

	"kopos/internal/agent"
	"kopos/internal/agent/memory"
	"kopos/internal/agent/policy"
	"kopos/internal/agent/skills"
	agenttools "kopos/internal/agent/tools"
	"kopos/internal/appstate"
	"kopos/internal/core"
	"kopos/internal/db"
	"kopos/internal/errbus"
	"kopos/internal/llm"
	"kopos/internal/pipeline"
	"kopos/internal/pipeline/classify"
	"kopos/internal/pipeline/turnsettings"
)

// LocalPipelineRuntime is the local, non-HTTP runtime used by CLI commands that
// need the canonical pipeline without starting the daemon web server or touching
// channel adapters.
type LocalPipelineRuntime = BenchmarkRuntime

// BenchmarkRuntime is retained for model exercise compatibility. It is a local,
// non-HTTP runtime that deliberately builds only the subsystems required to
// execute the pipeline for CLI-owned turns.
type BenchmarkRuntime struct {
	Pipeline pipeline.Runner
	Store    *db.Store

	bgWorker *core.BackgroundWorker
	errBus   *errbus.ErrorBus
	cancel   context.CancelFunc
	// stopSidecar tears down a chat host THIS runtime started. Nil when one was already
	// serving, so a runtime never stops a sidecar it does not own.
	stopSidecar func()
	// turnWorkspaceRoot is the run's scratch root when the workspace is isolated, and
	// empty otherwise. turnSeq numbers the turn workspaces created inside it.
	turnWorkspaceRoot string
	turnSeq           atomic.Int64
}

// pipelineRuntimeOptions distinguishes the isolated benchmark runtime from the
// real-workspace local runtimes that share this constructor. The benchmark must
// act in a throwaway workspace; a tui or media-capture turn acts in the operator's
// real one.
type pipelineRuntimeOptions struct {
	isolateWorkspace bool
	// noOperator says NOBODY can answer an approval gate on this runtime. The
	// benchmark runs unattended, so a gated call can only run out
	// approvals.timeout_seconds and then deny. It is a separate property from
	// isolateWorkspace on purpose: the reason the benchmark must not gate is the
	// missing operator, not the throwaway workspace.
	noOperator bool
}

func NewLocalPipelineRuntime(ctx context.Context, cfg *core.Config, store *db.Store) (*LocalPipelineRuntime, error) {
	// A local CLI turn (tui, media capture) acts in the operator's REAL workspace.
	return newPipelineRuntime(ctx, cfg, store, pipelineRuntimeOptions{})
}

func NewBenchmarkRuntime(ctx context.Context, cfg *core.Config, store *db.Store) (*BenchmarkRuntime, error) {
	// A benchmark turn acts in an isolated scratch workspace so a model-invented
	// write neither litters production nor moves the score (establishBenchmarkWorkspace).
	return newPipelineRuntime(ctx, cfg, store, pipelineRuntimeOptions{isolateWorkspace: true, noOperator: true})
}

func newPipelineRuntime(ctx context.Context, cfg *core.Config, store *db.Store, opts pipelineRuntimeOptions) (*BenchmarkRuntime, error) {
	if cfg == nil {
		return nil, fmt.Errorf("benchmark runtime: config is required")
	}
	if store == nil {
		return nil, fmt.Errorf("benchmark runtime: store is required")
	}

	// Resolve the workspace the model acts in. A benchmark gets an isolated scratch
	// dir; every other local runtime uses the operator's real workspace. The agent's
	// persona config (OS/FIRMWARE/OPERATOR/DIRECTIVES.toml) is still read from the
	// real workspace below, so an isolated benchmark still measures the real agent.
	// Resolve it BEFORE the sidecar spins up so a workspace failure aborts cheaply.
	modelWorkspace := cfg.Agent.Workspace
	if opts.isolateWorkspace {
		scratch, err := establishBenchmarkWorkspace(cfg)
		if err != nil {
			return nil, err
		}
		modelWorkspace = scratch
	}

	// Start the bundled chat host if nothing is serving, BEFORE the provider list is built:
	// the prune below probes reachability, and a benchmark that silently drops the local
	// provider measures a different set of models than the operator asked for.
	stopChat, startedChat, sidecarErr := ensureBenchmarkChatSidecar(ctx, cfg)
	if sidecarErr != nil {
		// Fail the run rather than measure. A benchmark that cannot attribute its rows to a known
		// model produces numbers that are all plausible and all about the wrong thing.
		return nil, sidecarErr
	}

	// Start the bundled embedder on the same terms, and BEFORE benchmarkEmbeddingClient below
	// resolves the bundled provider. Without this the client resolves to the n-gram floor and
	// every semantic retrieval score is a hard zero (see ensureBenchmarkEmbedderSidecar).
	stopEmbedder, startedEmbedder, embedErr := ensureBenchmarkEmbedderSidecar(ctx, cfg)
	if embedErr != nil {
		stopChat()
		return nil, embedErr
	}

	// One teardown for both halves of the stack, so every early return below stops what this
	// runtime started without each site having to know how many hosts there are.
	stopSidecar := func() {
		stopEmbedder()
		stopChat()
	}
	startedSidecar := startedChat || startedEmbedder

	providers := pruneUnreachableBundledChat(benchmarkProviders(cfg), func() bool {
		return bundledChatSidecarReachable(ctx)
	})

	ks, ksErr := core.OpenKeystoreMachineForConfig(cfg)
	if ksErr != nil {
		log.Warn().Err(ksErr).Msg("keystore: failed to open, benchmark provider key management unavailable")
	}
	llm.InstallKeystoreResolver(ks)

	bgWorker := core.NewBackgroundWorker(32)
	errBusCtx, cancel := context.WithCancel(ctx)
	errBus := errbus.NewErrorBus(errBusCtx, 256, &errbus.LogSubscriber{}, errbus.NewMetricSubscriber(), errbus.NewRingBufferSubscriber(1000))

	llmSvc, err := newBenchmarkLLMService(ctx, cfg, store, providers, llm.KeystoreResolver(ks), bgWorker, errBus)
	if err != nil {
		cancel()
		stopSidecar()
		return nil, err
	}
	llmSvc.SeedStartup(ctx, store)

	injection := agent.NewInjectionDetector()
	policyEngine := policy.NewEngine(benchmarkPolicyConfig(cfg, modelWorkspace))
	// THE BENCHMARK HAS NO OPERATOR, SO IT MUST NEVER GATE. A gated call waits for a human
	// decision that cannot arrive in an unattended run, so it can only run out
	// approvals.timeout_seconds and then deny. The wait is pure harness latency and it also
	// CORRUPTS THE MEASUREMENT: the row is scored as a model timeout although the model
	// answered. Measured on loyd 2026-11-21, turn e94003fa6d8d1a75e1227ce4468a646a: the model
	// finished in 95.3s with a write_file call, the gate waited 804.6s for nobody, and the row
	// was recorded as CODING:C0 900.0s "provider_timeout" (Jon, 2026-11-21).
	//
	// BlockedTools is KEPT. A block is a refusal, not a wait: it costs no wall-clock and it is
	// the one approvals behavior whose verdict does not need a person.
	//
	// THE DISABLE IS SCOPED TO opts.noOperator. A tui or media-capture turn runs in front of
	// the operator who started it, so its gate CAN be answered. Disabling approvals there would
	// remove a real authorization boundary from an interactive session, which no measurement
	// problem justifies.
	approvalsCfg := policy.ApprovalsConfig{BlockedTools: cfg.Approvals.BlockedTools}
	if !opts.noOperator {
		approvalsCfg = policy.ApprovalsConfig{
			Enabled:        cfg.Approvals.Enabled,
			GatedTools:     effectiveGatedTools(cfg),
			BlockedTools:   cfg.Approvals.BlockedTools,
			TimeoutSeconds: cfg.Approvals.TimeoutSeconds,
			Rules:          approvalRules(cfg.Approvals.Rules),
			Approvers:      cfg.Approvals.Approvers,
		}
	}
	approvalMgr := policy.NewApprovalManager(approvalsCfg)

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
	retriever := memory.NewRetriever(benchmarkRetrievalConfig(cfg), memory.TierBudget{
		Working:      cfg.Memory.WorkingBudget / 100.0,
		Episodic:     cfg.Memory.EpisodicBudget / 100.0,
		Semantic:     cfg.Memory.SemanticBudget / 100.0,
		Procedural:   cfg.Memory.ProceduralBudget / 100.0,
		Relationship: cfg.Memory.RelationshipBudget / 100.0,
	}, store)

	embedClient := benchmarkEmbeddingClient(cfg)
	tools, err := benchmarkToolRegistry(ctx, cfg, store, embedClient)
	if err != nil {
		cancel()
		stopSidecar()
		return nil, err
	}
	memMgr.SetEmbeddingClient(embedClient)
	retriever.SetEmbeddingClient(embedClient)
	retriever.SetCompleter(llmSvc)

	skillLoader := skills.NewLoader()
	skillMatcher := skills.NewMatcher(nil)
	skillInv := newSkillInventory(cfg, store, skillLoader, skillMatcher)
	loadedSkills, err := skillInv.Reload(ctx)
	if err != nil {
		cancel()
		stopSidecar()
		return nil, fmt.Errorf("benchmark runtime: skill inventory reload: %w", err)
	}

	basePromptCfg, err := benchmarkPromptConfig(cfg, tools, loadedSkills, modelWorkspace)
	if err != nil {
		cancel()
		stopSidecar()
		return nil, fmt.Errorf("benchmark runtime: boundary secret: %w", err)
	}
	pipe := newBenchmarkPipeline(benchmarkPipelineParams{
		cfg:            cfg,
		modelWorkspace: modelWorkspace,
		store:          store,
		llmSvc:         llmSvc,
		tools:          tools,
		injection:      injection,
		policyEngine:   policyEngine,
		approvalMgr:    approvalMgr,
		memMgr:         memMgr,
		retriever:      retriever,
		embedClient:    embedClient,
		skillMatcher:   skillMatcher,
		skillInv:       skillInv,
		basePromptCfg:  basePromptCfg,
		bgWorker:       bgWorker,
		errBus:         errBus,
	})

	rt := &BenchmarkRuntime{
		Pipeline: pipe,
		Store:    store,
		bgWorker: bgWorker,
		errBus:   errBus,
		cancel:   cancel,
	}
	if startedSidecar {
		rt.stopSidecar = stopSidecar
	}
	if opts.isolateWorkspace {
		rt.turnWorkspaceRoot = modelWorkspace
	}
	return rt, nil
}

func (r *BenchmarkRuntime) Close() {
	if r == nil {
		return
	}
	if r.cancel != nil {
		r.cancel()
	}
	if r.bgWorker != nil {
		r.bgWorker.Drain(5 * time.Second)
	}
	if r.errBus != nil {
		r.errBus.Drain(3 * time.Second)
	}
	// Last: the sidecar outlives the pipeline that was using it, so it is stopped only after
	// in-flight work has drained.
	if r.stopSidecar != nil {
		r.stopSidecar()
	}
}

// newBenchmarkLLMService constructs the LLM service for the benchmark runtime
// from the resolved provider list and routing config.
func newBenchmarkLLMService(ctx context.Context, cfg *core.Config, store *db.Store, providers []llm.Provider, resolveKey llm.KeyResolverFunc, bgWorker *core.BackgroundWorker, errBus *errbus.ErrorBus) (*llm.Service, error) {
	llmSvc, err := llm.NewService(llm.ServiceConfig{
		// The service resolves keys through the keystore it was HANDED, rather than whatever was
		// last installed process-wide (KOP-120 (#354)).
		KeyResolver: resolveKey,
		Providers:   providers,
		Primary:     cfg.Models.Primary,
		Fallbacks:   cfg.Models.Fallback,
		// Every service in the process spends against the SAME daily total, so each one carries
		// the ceiling. Auxiliary services have no operator channel, so they refuse rather than ask.
		DailyInferenceBudget: cfg.Treasury.DailyInferenceBudget,
		// The MEASURED window of every route served by the bundled chat host. It is what the
		// dispatch guard refuses an oversized request against (KOP-201).
		BundledChatCtxSize: resolveChatTuning(cfg).CtxSize,
		Policies:           llm.EffectiveModelPolicies(ctx, store, cfg.Models.Policy),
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
		return nil, fmt.Errorf("benchmark runtime: init LLM: %w", err)
	}
	return llmSvc, nil
}

// benchmarkPipelineParams carries the constructed runtime dependencies into
// newBenchmarkPipeline so the pipeline wiring lives apart from NewBenchmarkRuntime.
type benchmarkPipelineParams struct {
	cfg *core.Config
	// modelWorkspace is the workspace the model's tool writes resolve against --
	// scratch for a benchmark, the real workspace otherwise. It is NOT cfg.Agent.Workspace.
	modelWorkspace string
	store          *db.Store
	llmSvc         *llm.Service
	tools          *agent.ToolRegistry
	injection      *agent.InjectionDetector
	policyEngine   *policy.Engine
	approvalMgr    *policy.ApprovalManager
	memMgr         *memory.Manager
	retriever      *memory.Retriever
	embedClient    *llm.EmbeddingClient
	skillMatcher   *skills.Matcher
	skillInv       *skillInventory
	basePromptCfg  agent.PromptConfig
	bgWorker       *core.BackgroundWorker
	errBus         *errbus.ErrorBus
}

// newBenchmarkPipeline assembles the benchmark pipeline from already-constructed
// dependencies, wiring the same adapter set the daemon uses at boot.
func newBenchmarkPipeline(p benchmarkPipelineParams) *pipeline.Pipeline {
	cfg := p.cfg
	toolSearchCfg := resolveToolSearchConfig(cfg.ToolSearch)
	// The benchmark must measure the same frozen persona surface the daemon serves
	// (KOP-419), so it resolves it through the same helper boot uses. The OS.toml load
	// mirrors benchmarkPromptConfig: a missing or unreadable file falls back to the
	// default persona, which configures no toolset and so freezes nothing.
	osCfg, err := core.LoadOsConfig(cfg.Agent.Workspace, "OS.toml")
	if err != nil {
		osCfg = core.DefaultOsConfig()
	}
	// The kept manifest scope mirrors boot. Boot fails on an unreadable manifest; the
	// benchmark warns and measures the unscoped surface instead.
	toolScope, err := appstate.LoadInstalledToolScope(cfg)
	if err != nil {
		log.Warn().Err(err).Msg("benchmark: persona tool scope unreadable; measuring the unscoped surface")
		toolScope = nil
	}
	persona := resolvePersonaSurface(toolScope, osCfg, p.tools)
	toolSearchCfg.CatalogScope = persona.scope
	personaToolNames := persona.names
	return pipeline.New(pipeline.PipelineDeps{
		Store:     p.store,
		LLM:       p.llmSvc,
		Injection: &injectionAdapter{det: p.injection},
		Retriever: &retrieverAdapter{r: p.retriever, intent: classify.NewSemanticIntentClassifier(p.embedClient)},
		Skills:    &skillAdapter{matcher: p.skillMatcher, tools: p.tools, store: p.store, policy: p.policyEngine, approvals: p.approvalMgr},
		Executor: &executorAdapter{
			llmSvc:                   p.llmSvc,
			store:                    p.store,
			tools:                    p.tools,
			policy:                   p.policyEngine,
			approvals:                p.approvalMgr,
			injection:                p.injection,
			memMgr:                   p.memMgr,
			embedClient:              p.embedClient,
			toolSearchCfg:            toolSearchCfg,
			promptConfig:             p.basePromptCfg,
			budgetCfg:                &cfg.ContextBudget,
			bundledChatCtxSize:       resolveChatTuning(cfg).CtxSize,
			cacheCfg:                 &cfg.Cache,
			useDigest:                false,
			maxTurnDuration:          time.Duration(cfg.Agent.AutonomyMaxTurnDurationSecs) * time.Second,
			maxReactTurns:            cfg.Agent.AutonomyMaxReactTurns,
			toolResultContextTokens:  cfg.Agent.ToolResultContextTokens,
			parallelToolWorkers:      cfg.Agent.ParallelToolWorkers,
			overflowParker:           newScratchpadOverflowParker(p.store),
			threatCautionCeiling:     core.ClaimSecurityConfigFromConfig(cfg).ThreatCautionCeiling,
			receiptRetentionMaxCount: cfg.Browser.ReceiptRetentionMaxCount,
			browserActuation:         browserActuationLabel(cfg.Browser),
			bashUnconfined:           bashUnconfined(cfg.Sandbox),
			bashExtraWritableRoots:   cfg.Sandbox.AllowedPaths,
			bashEnvPassthrough:       cfg.Sandbox.EnvPassthrough,
			protectedPaths:           cfg.ProtectedPaths(),
			toolRecorder:             &toolCallRecorderAdapter{store: p.store},
			skillNames:               p.skillInv.Names,
		},
		Ingestor: &ingestorAdapter{m: p.memMgr},
		Refiner:  &nicknameAdapter{llm: p.llmSvc, store: p.store},
		Streamer: &streamAdapter{
			bundledChatCtxSize: resolveChatTuning(cfg).CtxSize,
			llmSvc:             p.llmSvc,
			store:              p.store,
			tools:              p.tools,
			embedClient:        p.embedClient,
			toolSearchCfg:      toolSearchCfg,
			promptConfig:       p.basePromptCfg,
			budgetCfg:          &cfg.ContextBudget,
			cacheCfg:           &cfg.Cache,
			useDigest:          false,
			skillNames:         p.skillInv.Names,
		},
		Pruner: &prunerAdapter{
			tools:            p.tools,
			embedClient:      p.embedClient,
			toolSearchCfg:    toolSearchCfg,
			personaToolNames: personaToolNames,
		},
		Access: &capabilitySummaryAdapter{
			access: pipeline.ConfiguredAccessFromConfig(cfg),
		},
		BGWorker:      p.bgWorker,
		Embeddings:    p.embedClient,
		ErrBus:        p.errBus,
		Workspace:     p.modelWorkspace,
		AllowedPaths:  cfg.Security.AllowedPaths,
		ObsidianVault: cfg.Obsidian.VaultPath,
		CheckpointPolicy: &turnsettings.CheckpointPolicy{
			Enabled:       cfg.Context.CheckpointEnabled,
			IntervalTurns: cfg.Context.CheckpointIntervalTurns,
		},
	})
}

func benchmarkToolRegistry(ctx context.Context, cfg *core.Config, store *db.Store, ec *llm.EmbeddingClient) (*agent.ToolRegistry, error) {
	tools := agent.NewToolRegistry()
	tools.Register(&agenttools.EchoTool{})
	tools.Register(&agenttools.BashTool{})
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
	tools.Register(&agenttools.CronTool{})
	tools.Register(&agenttools.RuntimeContextTool{})
	tools.Register(&agenttools.MemoryStatsTool{})
	introspection := agenttools.NewIntrospectionTool(cfg.Agent.Name, "0.1.0", tools.Names)
	tools.Register(introspection)
	tools.Register(agenttools.NewIntrospectionAliasTool("introspection", introspection))
	tools.Register(&agenttools.RequestToolsTool{})
	tools.Register(&agenttools.GetToolListTool{})
	tools.Register(&agenttools.SearchCapabilitiesTool{})
	tools.Register(&agenttools.FetchAssetTool{})
	tools.Register(agenttools.NewMechanicRepairTool(store, cfg.Mechanic.QuarantineRetentionDays, cfg.Sessions.RetentionDays, &cfg.Memory.Retention))
	tools.Register(agenttools.NewMemoryRecallToolWithBatchMax(store, cfg.Memory.RecallBatchMax))
	tools.Register(agenttools.NewScratchpadTool(store))
	tools.Register(agenttools.NewGraphQueryTool(store))
	tools.Register(agenttools.NewWorkflowSearchTool(store))
	tools.Register(agenttools.NewPolicyIngestTool(store, cfg.Agent.Name))
	tools.Register(&agenttools.ChannelHealthTool{})
	tools.Register(&agenttools.SubagentStatusTool{})
	tools.Register(&agenttools.SubagentRosterTool{})
	tools.Register(&agenttools.AvailableSkillsTool{})
	tools.Register(agenttools.NewComposeSkillTool(core.SkillsDir(cfg)))
	tools.Register(&agenttools.ComposeSubagentTool{})
	tools.Register(&agenttools.OrchestrateSubagentsTool{})
	tools.Register(&agenttools.TaskStatusTool{})
	tools.Register(&agenttools.ListOpenTasksTool{})
	tools.Register(&agenttools.RetryTaskTool{})
	tools.Register(&agenttools.CreateTableTool{})
	tools.Register(&agenttools.QueryTableTool{})
	tools.Register(&agenttools.InsertRowTool{})
	tools.Register(&agenttools.AlterTableTool{})
	tools.Register(&agenttools.DropTableTool{})
	registerWebTools(tools, cfg.WebTools)
	if pluginRegistry, err := buildPluginRegistry(cfg); err == nil && pluginRegistry != nil {
		agenttools.RegisterPluginTools(tools, pluginRegistry)
	} else if err != nil {
		log.Warn().Err(err).Msg("benchmark runtime: plugin registry unavailable")
	}
	// get_tool_list ranks by descriptor embeddings. Without them every bench turn abstains with
	// no_descriptor_embeddings and the run measures a catalog the daemon never serves. The run
	// fails instead, as it does for an embedder that is not proven (ensureBenchmarkEmbedderSidecar).
	if err := tools.EmbedDescriptors(ctx, ec); err != nil {
		return nil, fmt.Errorf("benchmark runtime: embed tool descriptors: %w", err)
	}
	return tools, nil
}
