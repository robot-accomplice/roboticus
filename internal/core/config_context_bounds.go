package core

// Defaults for config-driven context and memory bounds (KOP-176).
// Each corresponding config field uses 0 = auto, resolving to these defaults.
const (
	DefaultMemoryActiveContextBudgetTokens   = 512
	DefaultMemoryToolSummaryMaxChars         = 150
	DefaultSessionHistoryRehydrationMessages = 16
	DefaultWebMaxFetchDownloadBytes          = 256 * 1024
	DefaultCompactionKeepRecentMessages         = 4
	DefaultCompactionBudgetTokens               = 1024
	DefaultCompactionMaxPreviousDigestRunes     = 600
	DefaultCompactionUserVerbatimMaxRunes       = 240
	DefaultSessionSiblingAwarenessWindowMinutes = 30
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

// EffectiveSiblingAwarenessWindowMinutes returns how many minutes back a session
// checks for recently completed sibling sessions (0 = auto; negative disables).
func (s SessionsConfig) EffectiveSiblingAwarenessWindowMinutes() int {
	if s.SiblingAwarenessWindowMinutes < 0 {
		return 0
	}
	return orDefault(s.SiblingAwarenessWindowMinutes, DefaultSessionSiblingAwarenessWindowMinutes)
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

// EffectiveUserVerbatimMaxRunes returns the rune threshold below which older user messages
// stay 100% verbatim. A negative value disables long-user compaction.
func (c CompactionConfig) EffectiveUserVerbatimMaxRunes() int {
	if c.UserVerbatimMaxRunes < 0 {
		return c.UserVerbatimMaxRunes
	}
	return orDefault(c.UserVerbatimMaxRunes, DefaultCompactionUserVerbatimMaxRunes)
}

// EffectiveDeduplicateAssistantEchoes reports whether older assistant sentences that only
// repeat facts already present in a newer digest message should be dropped (default true).
func (c CompactionConfig) EffectiveDeduplicateAssistantEchoes() bool {
	if c.DeduplicateAssistantEchoes == nil {
		return true
	}
	return *c.DeduplicateAssistantEchoes
}
