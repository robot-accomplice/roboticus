package core

// Defaults for config-driven context and memory bounds (KOP-176).
// Each corresponding config field uses 0 = auto, resolving to these defaults.
const (
	DefaultMemoryActiveContextBudgetTokens   = 512
	DefaultMemoryToolSummaryMaxChars         = 150
	DefaultSessionHistoryRehydrationMessages = 16
	DefaultWebMaxFetchDownloadBytes          = 256 * 1024
)

// EffectiveActiveContextBudgetTokens returns the token budget for the active
// working-memory fallback when full retrieval did not populate context.
func (m MemoryConfig) EffectiveActiveContextBudgetTokens() int {
	return orDefault(m.ActiveContextBudgetTokens, DefaultMemoryActiveContextBudgetTokens)
}

// EffectiveToolSummaryMaxChars returns the character cap for tool-output
// summaries and compacted memory entries.
func (m MemoryConfig) EffectiveToolSummaryMaxChars() int {
	return orDefault(m.ToolSummaryMaxChars, DefaultMemoryToolSummaryMaxChars)
}

// EffectiveHistoryRehydrationMessages returns how many recent persisted session
// messages are reloaded when rebuilding conversation context.
func (s SessionsConfig) EffectiveHistoryRehydrationMessages() int {
	if s.HistoryRehydrationMessages <= 0 {
		return DefaultSessionHistoryRehydrationMessages
	}
	return s.HistoryRehydrationMessages
}

// EffectiveMaxFetchDownloadBytes returns the byte download cap for http_fetch.
func (w WebToolsConfig) EffectiveMaxFetchDownloadBytes() int {
	if w.MaxFetchDownloadBytes <= 0 {
		return DefaultWebMaxFetchDownloadBytes
	}
	return w.MaxFetchDownloadBytes
}
