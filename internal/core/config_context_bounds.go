package core

// Defaults for config-driven context and memory bounds (KOP-176).
// Each corresponding config field uses 0 = auto, resolving to these defaults.
const (
	DefaultMemoryActiveContextBudgetTokens   = 512
	DefaultMemoryToolSummaryMaxChars         = 150
	DefaultSessionHistoryRehydrationMessages = 16
	DefaultWebMaxFetchDownloadBytes          = 256 * 1024
	DefaultCompactionKeepRecentMessages      = 4
	DefaultCompactionBudgetTokens            = 1024
	DefaultCompactionMaxPreviousDigestRunes  = 600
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

// EffectiveKeepRecentMessages returns how many most-recent messages stay verbatim
// outside the compaction window.
func (c CompactionConfig) EffectiveKeepRecentMessages() int {
	return orDefault(c.KeepRecentMessages, DefaultCompactionKeepRecentMessages)
}

// EffectiveBudgetTokens returns the advisory token budget for compaction chaff compression.
func (c CompactionConfig) EffectiveBudgetTokens() int {
	return orDefault(c.BudgetTokens, DefaultCompactionBudgetTokens)
}

// EffectiveMaxPreviousDigestRunes returns the rune cap for carried prior digest summaries.
func (c CompactionConfig) EffectiveMaxPreviousDigestRunes() int {
	return orDefault(c.MaxPreviousDigestRunes, DefaultCompactionMaxPreviousDigestRunes)
}
