package core

import "testing"

func TestContextBoundsConfig_AutoDefaultsAndOverrides(t *testing.T) {
	cfg := DefaultConfig()
	if got := cfg.Memory.EffectiveActiveContextBudgetTokens(); got != DefaultMemoryActiveContextBudgetTokens {
		t.Fatalf("EffectiveActiveContextBudgetTokens() = %d, want %d", got, DefaultMemoryActiveContextBudgetTokens)
	}
	if got := cfg.Memory.EffectiveToolSummaryMaxChars(); got != DefaultMemoryToolSummaryMaxChars {
		t.Fatalf("EffectiveToolSummaryMaxChars() = %d, want %d", got, DefaultMemoryToolSummaryMaxChars)
	}
	if got := cfg.Sessions.EffectiveHistoryRehydrationMessages(); got != DefaultSessionHistoryRehydrationMessages {
		t.Fatalf("EffectiveHistoryRehydrationMessages() = %d, want %d", got, DefaultSessionHistoryRehydrationMessages)
	}
	if got := cfg.WebTools.EffectiveMaxFetchDownloadBytes(); got != DefaultWebMaxFetchDownloadBytes {
		t.Fatalf("EffectiveMaxFetchDownloadBytes() = %d, want %d", got, DefaultWebMaxFetchDownloadBytes)
	}

	cfg.Memory.ActiveContextBudgetTokens = 1024
	cfg.Memory.ToolSummaryMaxChars = 400
	cfg.Sessions.HistoryRehydrationMessages = 80
	cfg.WebTools.MaxFetchDownloadBytes = 512 * 1024

	if got := cfg.Memory.EffectiveActiveContextBudgetTokens(); got != 1024 {
		t.Fatalf("override ActiveContextBudgetTokens = %d, want 1024", got)
	}
	if got := cfg.Memory.EffectiveToolSummaryMaxChars(); got != 400 {
		t.Fatalf("override ToolSummaryMaxChars = %d, want 400", got)
	}
	if got := cfg.Sessions.EffectiveHistoryRehydrationMessages(); got != 80 {
		t.Fatalf("override HistoryRehydrationMessages = %d, want 80", got)
	}
	if got := cfg.WebTools.EffectiveMaxFetchDownloadBytes(); got != 512*1024 {
		t.Fatalf("override MaxFetchDownloadBytes = %d, want %d", got, 512*1024)
	}
}

func TestContextBoundsConfig_RejectsNegativeMemoryBounds(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Memory.ActiveContextBudgetTokens = -1
	if err := cfg.validateMemoryRetrieval(); err == nil {
		t.Fatal("expected error for negative active_context_budget_tokens")
	}

	cfg = DefaultConfig()
	cfg.Memory.ToolSummaryMaxChars = -5
	if err := cfg.validateMemoryRetrieval(); err == nil {
		t.Fatal("expected error for negative tool_summary_max_chars")
	}
}
