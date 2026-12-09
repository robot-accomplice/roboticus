package daemon

import (
	"kopos/internal/agent"
	"kopos/internal/agent/memory"
	"kopos/internal/agent/policy"
	"kopos/internal/agent/skills"
	"kopos/internal/core"
	"kopos/internal/db"
	"kopos/internal/llm"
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
	retrievalCfg.LLMReranker.Model = effectiveLLMRerankerModel(cfg)
	return retrievalCfg
}

func benchmarkEmbeddingClient(cfg *core.Config) *llm.EmbeddingClient {
	// The bundled engine has NO entry in cfg.Providers, so the lookup below cannot find it and
	// falls through to the n-gram floor. That is sound only because newPipelineRuntime calls
	// ensureBenchmarkEmbedderSidecar first and fails the run when the host is not serving valid
	// nomic vectors: by the time this returns, the port is proven.
	if llm.EffectiveEmbeddingEngine(cfg) == llm.EngineBundled {
		port := llm.SidecarPortFromEnv(llm.EnvEmbedderPort, llm.DefaultSidecarPort)
		return llm.NewEmbeddingClient(llm.SidecarProvider(port))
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
// process that runs without the daemon: the recall evaluation of `kopos memory recall-eval`.
// Memory search is keyword-only, so it needs no embedder. It has no intent classifier and no
// LLM reranker completer; a turn in the daemon has both.
// search selects the bake-off candidate (docs/decisions/2026-12-09-memory-search.md).
func NewLocalRetriever(cfg *core.Config, store *db.Store, search memory.SearchCandidate) *memory.Retriever {
	retrievalCfg := benchmarkRetrievalConfig(cfg)
	retrievalCfg.Search = search
	return memory.NewRetriever(retrievalCfg, memory.TierBudget{
		Working:      cfg.Memory.WorkingBudget / 100.0,
		Episodic:     cfg.Memory.EpisodicBudget / 100.0,
		Semantic:     cfg.Memory.SemanticBudget / 100.0,
		Procedural:   cfg.Memory.ProceduralBudget / 100.0,
		Relationship: cfg.Memory.RelationshipBudget / 100.0,
	}, store)
}
