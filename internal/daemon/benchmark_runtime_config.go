package daemon

import (
	"context"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agent"
	"roboticus/internal/agent/memory"
	"roboticus/internal/agent/policy"
	"roboticus/internal/agent/skills"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/errbus"
	"roboticus/internal/keystore"
	"roboticus/internal/llm"
)

// This file holds the per-subsystem config builders for the benchmark/local
// pipeline runtime, split from benchmark_runtime.go by responsibility (~500-line
// cap): the runtime file wires the subsystems together, these functions translate
// core.Config into each subsystem's own config.

// modelWorkspace is the workspace the model's tools act in (an isolated scratch dir for a
// benchmark). The policy must allow absolute paths under it, as the tool sandbox does.
func benchmarkPolicyConfig(cfg *core.Config, modelWorkspace string) policy.Config {
	policyCfg := policy.DefaultConfig()
	policyCfg.MaxTransferCents = int64(cfg.Treasury.PerPaymentCap * 100)
	policyCfg.RateLimitPerMinute = 30
	policyCfg.WorkspaceOnly = cfg.Security.IsWorkspaceConfined()
	policyCfg.AllowedPaths = cfg.Security.AllowedPaths
	policyCfg.BashConfined = cfg.Sandbox.ConfineBash
	policyCfg.Workspace = modelWorkspace
	return policyCfg
}

// retrievalConfigFrom is the memory retrieval config of an instance, for the daemon, the benchmark
// and the recall evaluation alike, so they never measure different settings.
func retrievalConfigFrom(cfg *core.Config) memory.RetrievalConfig {
	retrievalCfg := memory.DefaultRetrievalConfig()
	retrievalCfg.Settings = cfg.Memory.RetrievalSettings()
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
	return retrievalCfg
}

// tierBudgetFrom is the share of the turn memory budget each tier gets (memory.*_budget, in percent).
func tierBudgetFrom(cfg *core.Config) memory.TierBudget {
	return memory.TierBudget{
		Working:      cfg.Memory.WorkingBudget / 100.0,
		Episodic:     cfg.Memory.EpisodicBudget / 100.0,
		Semantic:     cfg.Memory.SemanticBudget / 100.0,
		Procedural:   cfg.Memory.ProceduralBudget / 100.0,
		Relationship: cfg.Memory.RelationshipBudget / 100.0,
	}
}

func benchmarkEmbeddingClient(cfg *core.Config) *llm.EmbeddingClient {
	// The bundled engine has NO entry in cfg.Providers, so the lookup below cannot find it and
	// falls through to the n-gram floor. That is sound only because newPipelineRuntime calls
	// ensureBenchmarkEmbedderSidecar first and fails the run when the host is not serving valid
	// nomic vectors: by the time this returns, the port is proven.
	if llm.EffectiveEmbeddingEngine(cfg) == llm.EngineBundled {
		// Bind as the daemon does (embedder_sidecar.go): with the GGUF runtime token, so the query
		// vectors carry the embedding_version of the stored ones. Without it the version ends in
		// "|" and matches no stored vector (KOP-417 compares only equal versions).
		port := llm.SidecarPortFromEnv(llm.EnvEmbedderPort, llm.DefaultSidecarPort)
		ec := llm.NewEmbeddingClient(nil)
		ec.BindProvider(llm.SidecarProvider(port), llm.SidecarRuntimeToken(llm.BundledNomicGGUF))
		return ec
	}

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

// benchmarkPromptConfig builds the base prompt config. The agent's persona
// (OS/FIRMWARE/OPERATOR/DIRECTIVES.toml) is read from cfg.Agent.Workspace so the
// benchmark measures the REAL configured agent, while modelWorkspace -- which may be
// an isolated scratch dir -- is the working directory presented to the model and the
// one its tool writes resolve against.
func benchmarkPromptConfig(cfg *core.Config, tools *agent.ToolRegistry, loadedSkills []*skills.Skill, modelWorkspace string) (agent.PromptConfig, error) {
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
		Workspace:   modelWorkspace,
		Skills:      skillNames,
		Model:       cfg.Models.Primary,
		ToolNames:   tools.Names(),
		ToolDescs:   tools.NamesWithDescriptions(),
		BoundaryKey: boundaryKey,
	}, nil
}

// NewLocalRetriever builds the memory retriever a turn uses, from the configuration, for a
// process that runs without the daemon: the recall evaluation of `roboticus memory recall-eval`.
// It has no embedder (see LocalEmbedder), no intent classifier and no LLM reranker completer;
// a turn in the daemon has all three.
// search selects the bake-off candidate (docs/decisions/2026-12-09-memory-search.md).
func NewLocalRetriever(cfg *core.Config, store *db.Store, search memory.SearchCandidate) *memory.Retriever {
	retrievalCfg := retrievalConfigFrom(cfg)
	retrievalCfg.Search = search
	return memory.NewRetriever(retrievalCfg, tierBudgetFrom(cfg), store)
}

// LocalEmbedder returns the embedding client a turn uses, for a process that runs without the
// daemon: the recall evaluation. It adopts an embedder that is already serving (a running
// daemon's) or starts one through the daemon's own startup path, and fails when the embedder
// does not return valid vectors, so a run never measures the n-gram fallback by accident.
// stop releases an embedder this call started; it does nothing for an adopted one.
func LocalEmbedder(ctx context.Context, cfg *core.Config) (*llm.EmbeddingClient, func(), error) {
	stop, _, err := ensureBenchmarkEmbedderSidecar(ctx, cfg)
	if err != nil {
		return nil, func() {}, err
	}
	return benchmarkEmbeddingClient(cfg), stop, nil
}

// LocalCompleter is the model service a retrieval stage of the memory search bake-off calls (C7),
// built as a benchmark run builds it: the bundled chat host is started if nothing serves it, and
// the configured primary model answers. The stop function stops what this call started.
func LocalCompleter(ctx context.Context, cfg *core.Config, store *db.Store) (llm.Completer, func(), error) {
	stopChat, _, err := ensureBenchmarkChatSidecar(ctx, cfg)
	if err != nil {
		return nil, func() {}, err
	}
	providers := pruneUnreachableBundledChat(benchmarkProviders(cfg), func() bool {
		return bundledChatSidecarReachable(ctx)
	})
	ks, ksErr := keystore.OpenKeystoreMachineForConfig(cfg)
	if ksErr != nil {
		log.Warn().Err(ksErr).Msg("keystore: failed to open; only keyless providers can answer")
	}
	bgWorker := core.NewBackgroundWorker(8)
	busCtx, cancel := context.WithCancel(ctx)
	bus := errbus.NewErrorBus(busCtx, 64, &errbus.LogSubscriber{})
	svc, err := newBenchmarkLLMService(ctx, cfg, store, providers, llm.KeystoreResolver(ks), bgWorker, bus)
	if err != nil {
		cancel()
		stopChat()
		return nil, func() {}, err
	}
	return svc, func() { cancel(); stopChat() }, nil
}
