package core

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
		Retention:                DefaultMemoryRetention(),
	}
}

// DefaultMemoryRetention returns the built-in memory lifecycle thresholds (the pre-KOP-286 values).
// A nil *MemoryRetentionConfig anywhere downstream means "use these".
func DefaultMemoryRetention() MemoryRetentionConfig {
	return MemoryRetentionConfig{
		DecayFactor: DefaultMemoryDecayFactor,
		DecayFloor:  DefaultMemoryDecayFloor,
		ColdDays:    DefaultMemoryColdDays,
		StaleDays:   DefaultMemoryStaleDays,
	}
}
