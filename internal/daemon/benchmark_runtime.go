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
	"roboticus/internal/pipeline"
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
	errBus   *core.ErrorBus
	cancel   context.CancelFunc
}

func NewLocalPipelineRuntime(ctx context.Context, cfg *core.Config, store *db.Store) (*LocalPipelineRuntime, error) {
	return NewBenchmarkRuntime(ctx, cfg, store)
}

func NewBenchmarkRuntime(ctx context.Context, cfg *core.Config, store *db.Store) (*BenchmarkRuntime, error) {
	if cfg == nil {
		return nil, fmt.Errorf("benchmark runtime: config is required")
	}
	if store == nil {
		return nil, fmt.Errorf("benchmark runtime: store is required")
	}

	providers := benchmarkProviders(cfg)

	ks, ksErr := core.OpenKeystoreMachineForConfig(cfg)
	if ksErr != nil {
		log.Warn().Err(ksErr).Msg("keystore: failed to open, benchmark provider key management unavailable")
	}
	if ks != nil && ks.IsUnlocked() {
		llm.KeyResolver = func(keystoreKey string) string {
			return ks.GetOrEmpty(keystoreKey)
		}
	}

	bgWorker := core.NewBackgroundWorker(32)
	errBusCtx, cancel := context.WithCancel(ctx)
	errBus := core.NewErrorBus(errBusCtx, 256, &core.LogSubscriber{}, core.NewMetricSubscriber(), core.NewRingBufferSubscriber(1000))

	llmSvc, err := newBenchmarkLLMService(ctx, cfg, store, providers, bgWorker, errBus)
	if err != nil {
		cancel()
		return nil, err
	}
	llmSvc.SeedStartup(ctx, store)

	tools := benchmarkToolRegistry(cfg, store)
	injection := agent.NewInjectionDetector()
	policyEngine := policy.NewEngine(benchmarkPolicyConfig(cfg))
	approvalMgr := policy.NewApprovalManager(policy.ApprovalsConfig{
		Enabled:        cfg.Approvals.Enabled,
		GatedTools:     cfg.Approvals.GatedTools,
		BlockedTools:   cfg.Approvals.BlockedTools,
		TimeoutSeconds: cfg.Approvals.TimeoutSeconds,
	})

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
	memMgr.SetEmbeddingClient(embedClient)
	retriever.SetEmbeddingClient(embedClient)
	retriever.SetCompleter(llmSvc)

	skillLoader := skills.NewLoader()
	skillMatcher := skills.NewMatcher(nil)
	skillInv := newSkillInventory(cfg, store, skillLoader, skillMatcher)
	loadedSkills, err := skillInv.Reload(ctx)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("benchmark runtime: skill inventory reload: %w", err)
	}

	basePromptCfg, err := benchmarkPromptConfig(cfg, tools, loadedSkills)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("benchmark runtime: boundary secret: %w", err)
	}
	pipe := newBenchmarkPipeline(benchmarkPipelineParams{
		cfg:           cfg,
		store:         store,
		llmSvc:        llmSvc,
		tools:         tools,
		injection:     injection,
		policyEngine:  policyEngine,
		approvalMgr:   approvalMgr,
		memMgr:        memMgr,
		retriever:     retriever,
		embedClient:   embedClient,
		skillMatcher:  skillMatcher,
		skillInv:      skillInv,
		basePromptCfg: basePromptCfg,
		bgWorker:      bgWorker,
		errBus:        errBus,
	})

	return &BenchmarkRuntime{
		Pipeline: pipe,
		Store:    store,
		bgWorker: bgWorker,
		errBus:   errBus,
		cancel:   cancel,
	}, nil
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
}

// newBenchmarkLLMService constructs the LLM service for the benchmark runtime
// from the resolved provider list and routing config.
func newBenchmarkLLMService(ctx context.Context, cfg *core.Config, store *db.Store, providers []llm.Provider, bgWorker *core.BackgroundWorker, errBus *core.ErrorBus) (*llm.Service, error) {
	llmSvc, err := llm.NewService(llm.ServiceConfig{
		Providers: providers,
		Primary:   cfg.Models.Primary,
		Fallbacks: cfg.Models.Fallback,
		Policies:  llm.EffectiveModelPolicies(ctx, store, cfg.Models.Policy),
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

// benchmarkProviders translates the operator config provider map into the
// llm.Provider slice the LLM service expects.
func benchmarkProviders(cfg *core.Config) []llm.Provider {
	providers := make([]llm.Provider, 0, len(cfg.Providers)+1)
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
	// The bundled-chat route is daemon-SYNTHESIZED at runtime (chat_sidecar.go: "ALWAYS
	// registered as a routing candidate"), NOT a cfg.Provider. So this standalone benchmark
	// runtime must register it the SAME way buildLLMService does (daemon_phases.go) or
	// `models exercise bundled-chat/bundled-local` finds no provider and reports "no providers
	// available" — it could not benchmark the bundled local host at all. Gated on
	// EffectiveChatHost, matching the daemon exactly.
	if _, enabled := llm.EffectiveChatHost(cfg); enabled {
		providers = append(providers, *llm.SidecarChatProvider(llm.SidecarPortFromEnv(llm.EnvChatSidecarPort, llm.DefaultChatSidecarPort)))
	}
	return providers
}

// benchmarkPipelineParams carries the constructed runtime dependencies into
// newBenchmarkPipeline so the pipeline wiring lives apart from NewBenchmarkRuntime.
type benchmarkPipelineParams struct {
	cfg           *core.Config
	store         *db.Store
	llmSvc        *llm.Service
	tools         *agent.ToolRegistry
	injection     *agent.InjectionDetector
	policyEngine  *policy.Engine
	approvalMgr   *policy.ApprovalManager
	memMgr        *memory.Manager
	retriever     *memory.Retriever
	embedClient   *llm.EmbeddingClient
	skillMatcher  *skills.Matcher
	skillInv      *skillInventory
	basePromptCfg agent.PromptConfig
	bgWorker      *core.BackgroundWorker
	errBus        *core.ErrorBus
}

// newBenchmarkPipeline assembles the benchmark pipeline from already-constructed
// dependencies, wiring the same adapter set the daemon uses at boot.
func newBenchmarkPipeline(p benchmarkPipelineParams) *pipeline.Pipeline {
	cfg := p.cfg
	toolSearchCfg := resolveToolSearchConfig(cfg.ToolSearch)
	return pipeline.New(pipeline.PipelineDeps{
		Store:     p.store,
		LLM:       p.llmSvc,
		Injection: &injectionAdapter{det: p.injection},
		Retriever: &retrieverAdapter{r: p.retriever},
		Skills:    &skillAdapter{matcher: p.skillMatcher, tools: p.tools, store: p.store},
		Executor: &executorAdapter{
			llmSvc:             p.llmSvc,
			store:              p.store,
			tools:              p.tools,
			policy:             p.policyEngine,
			approvals:          p.approvalMgr,
			injection:          p.injection,
			memMgr:             p.memMgr,
			embedClient:        p.embedClient,
			toolSearchCfg:      toolSearchCfg,
			promptConfig:       p.basePromptCfg,
			budgetCfg:          &cfg.ContextBudget,
			bundledChatCtxSize: resolveChatTuning(cfg).CtxSize,
			cacheCfg:           &cfg.Cache,
			useDigest:          false,
			maxTurnDuration:    time.Duration(cfg.Agent.AutonomyMaxTurnDurationSecs) * time.Second,
			toolRecorder:       &toolCallRecorderAdapter{store: p.store},
			skillNames:         p.skillInv.Names,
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
			tools:         p.tools,
			embedClient:   p.embedClient,
			toolSearchCfg: toolSearchCfg,
		},
		Capabilities: &capabilitySummaryAdapter{
			store:      p.store,
			tools:      p.tools,
			promptBase: p.basePromptCfg,
			skillNames: p.skillInv.Names,
			access:     pipeline.ConfiguredAccessFromConfig(cfg),
		},
		Access: &capabilitySummaryAdapter{
			access: pipeline.ConfiguredAccessFromConfig(cfg),
		},
		BGWorker:      p.bgWorker,
		Embeddings:    p.embedClient,
		ErrBus:        p.errBus,
		Workspace:     cfg.Agent.Workspace,
		AllowedPaths:  cfg.Security.AllowedPaths,
		ObsidianVault: cfg.Obsidian.VaultPath,
		CheckpointPolicy: &pipeline.CheckpointPolicy{
			Enabled:       cfg.Context.CheckpointEnabled,
			IntervalTurns: cfg.Context.CheckpointIntervalTurns,
		},
	})
}

func benchmarkToolRegistry(cfg *core.Config, store *db.Store) *agent.ToolRegistry {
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
	tools.Register(agenttools.NewMechanicRepairTool(store, cfg.Mechanic.QuarantineRetentionDays))
	tools.Register(agenttools.NewMemoryRecallTool(store))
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
	return tools
}

func benchmarkPolicyConfig(cfg *core.Config) policy.Config {
	policyCfg := policy.DefaultConfig()
	policyCfg.MaxTransferCents = int64(cfg.Treasury.PerPaymentCap * 100)
	policyCfg.RateLimitPerMinute = 30
	policyCfg.WorkspaceOnly = cfg.Security.IsWorkspaceConfined()
	policyCfg.AllowedPaths = cfg.Security.AllowedPaths
	return policyCfg
}

func benchmarkRetrievalConfig(cfg *core.Config) memory.RetrievalConfig {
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
	return retrievalCfg
}

func benchmarkEmbeddingClient(cfg *core.Config) *llm.EmbeddingClient {
	embedProviderName := cfg.Memory.EmbeddingProvider
	if embedProviderName == "" {
		for name, pc := range cfg.Providers {
			if pc.EmbeddingModel != "" || pc.EmbeddingPath != "" {
				embedProviderName = name
				break
			}
		}
	}
	if embedProviderName != "" {
		if pc, ok := cfg.Providers[embedProviderName]; ok {
			return llm.NewEmbeddingClient(&llm.Provider{
				Name:           embedProviderName,
				URL:            pc.URL,
				Format:         llm.APIFormat(pc.Format),
				EmbeddingPath:  pc.EmbeddingPath,
				EmbeddingModel: pc.EmbeddingModel,
				IsLocal:        pc.IsLocal,
			})
		}
	}
	return llm.NewEmbeddingClient(nil)
}

func benchmarkPromptConfig(cfg *core.Config, tools *agent.ToolRegistry, loadedSkills []*skills.Skill) (agent.PromptConfig, error) {
	boundaryKey, err := newBoundarySecret()
	if err != nil {
		return agent.PromptConfig{}, err
	}
	osCfg, err := core.LoadOsConfig(cfg.Agent.Workspace, "OS.toml")
	if err != nil {
		osCfg = core.DefaultOsConfig()
	}
	fwCfg, err := core.LoadFirmwareConfig(cfg.Agent.Workspace, "FIRMWARE.toml")
	if err != nil {
		fwCfg = core.DefaultFirmwareConfig()
	}
	opCfg, err := core.LoadOperatorConfig(cfg.Agent.Workspace, "OPERATOR.toml")
	if err != nil {
		opCfg = core.DefaultOperatorConfig()
	}
	dirCfg, err := core.LoadDirectivesConfig(cfg.Agent.Workspace, "DIRECTIVES.toml")
	if err != nil {
		dirCfg = core.DefaultDirectivesConfig()
	}
	skillNames := make([]string, 0, len(loadedSkills))
	for _, s := range loadedSkills {
		skillNames = append(skillNames, s.Name())
	}
	return agent.PromptConfig{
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
	}, nil
}
