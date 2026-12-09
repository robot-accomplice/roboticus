package core

import "fmt"

// MemoryRetrievalSettings is the memory retrieval part of MemoryConfig with every 0 = auto key
// resolved to its default. Read the settings through MemoryConfig.RetrievalSettings so the defaults
// live in one place.
type MemoryRetrievalSettings struct {
	TurnBudgetTokens             int
	ComplexBudgetFactor          float64
	LongConversationBudgetFactor float64
	LongConversationTurns        int
	CandidateLimit               int
	RRFK                         float64
	EvidenceTokens               int
	EvidenceMinItems             int
	WorkingScanRows              int
	GraphScanRows                int
	AmbientHours                 int
	AmbientRows                  int
	ProceduralStatRows           int
	ProceduralItemRows           int
	SkillMinSuccesses            int
	CharsPerToken                int
	FilteredSearchRows           int
}

// RetrievalSettings resolves the memory retrieval keys: a key of 0 takes its default.
func (m MemoryConfig) RetrievalSettings() MemoryRetrievalSettings {
	return MemoryRetrievalSettings{
		TurnBudgetTokens:             orDefault(m.TurnBudgetTokens, DefaultMemoryTurnBudgetTokens),
		ComplexBudgetFactor:          orDefault(m.ComplexBudgetFactor, DefaultMemoryComplexBudgetFactor),
		LongConversationBudgetFactor: orDefault(m.LongConversationBudgetFactor, DefaultMemoryLongConversationBudgetFactor),
		LongConversationTurns:        orDefault(m.LongConversationTurns, DefaultMemoryLongConversationTurns),
		CandidateLimit:               orDefault(m.CandidateLimit, DefaultMemoryCandidateLimit),
		RRFK:                         orDefault(m.RRFK, DefaultMemoryRRFK),
		EvidenceTokens:               orDefault(m.EvidenceTokens, DefaultMemoryEvidenceTokens),
		EvidenceMinItems:             orDefault(m.EvidenceMinItems, DefaultMemoryEvidenceMinItems),
		WorkingScanRows:              orDefault(m.WorkingScanRows, DefaultMemoryWorkingScanRows),
		GraphScanRows:                orDefault(m.GraphScanRows, DefaultMemoryGraphScanRows),
		AmbientHours:                 orDefault(m.AmbientHours, DefaultMemoryAmbientHours),
		AmbientRows:                  orDefault(m.AmbientRows, DefaultMemoryAmbientRows),
		ProceduralStatRows:           orDefault(m.ProceduralStatRows, DefaultMemoryProceduralStatRows),
		ProceduralItemRows:           orDefault(m.ProceduralItemRows, DefaultMemoryProceduralItemRows),
		SkillMinSuccesses:            orDefault(m.SkillMinSuccesses, DefaultMemorySkillMinSuccesses),
		CharsPerToken:                orDefault(m.CharsPerToken, DefaultMemoryCharsPerToken),
		FilteredSearchRows:           orDefault(m.FilteredSearchRows, DefaultMemoryFilteredSearchRows),
	}
}

// DefaultMemoryRetrievalSettings is RetrievalSettings of a config that sets none of the keys.
func DefaultMemoryRetrievalSettings() MemoryRetrievalSettings {
	return MemoryConfig{}.RetrievalSettings()
}

func orDefault[T int | float64](v, def T) T {
	if v == 0 {
		return def
	}
	return v
}

// validateMemoryRetrieval rejects a negative memory retrieval key; 0 means the default.
func (c *Config) validateMemoryRetrieval() error {
	m := c.Memory
	for _, k := range []struct {
		name string
		v    float64
	}{
		{"turn_budget_tokens", float64(m.TurnBudgetTokens)},
		{"complex_budget_factor", m.ComplexBudgetFactor},
		{"long_conversation_budget_factor", m.LongConversationBudgetFactor},
		{"long_conversation_turns", float64(m.LongConversationTurns)},
		{"candidate_limit", float64(m.CandidateLimit)},
		{"rrf_k", m.RRFK},
		{"evidence_tokens", float64(m.EvidenceTokens)},
		{"evidence_min_items", float64(m.EvidenceMinItems)},
		{"working_scan_rows", float64(m.WorkingScanRows)},
		{"graph_scan_rows", float64(m.GraphScanRows)},
		{"ambient_hours", float64(m.AmbientHours)},
		{"ambient_rows", float64(m.AmbientRows)},
		{"procedural_stat_rows", float64(m.ProceduralStatRows)},
		{"procedural_item_rows", float64(m.ProceduralItemRows)},
		{"skill_min_successes", float64(m.SkillMinSuccesses)},
		{"chars_per_token", float64(m.CharsPerToken)},
		{"filtered_search_rows", float64(m.FilteredSearchRows)},
	} {
		if k.v < 0 {
			return fmt.Errorf("%w: memory.%s must be 0 (auto) or positive, got %v", ErrConfig, k.name, k.v)
		}
	}
	return nil
}
