// Package turnsettings holds the operator settings that a pipeline applies to each turn. The
// pipeline builds one Settings value at construction from its deps and does not change it later.
package turnsettings

import (
	"sync"

	"roboticus/internal/core"
	"roboticus/internal/pipeline/tasksynth"
)

// CheckpointPolicy controls periodic context checkpoint behavior.
type CheckpointPolicy struct {
	Enabled       bool
	IntervalTurns int
}

// Settings is the set of per-turn operator settings for one pipeline.
type Settings struct {
	// ToolWorkLedgerEntries is session.tool_work_ledger_entries: how many prior actions a rebuilt
	// session replays as work already done (0 = auto, negative disables).
	ToolWorkLedgerEntries int
	// DelegationDisabled stops the dispatch of delegated subagent work. Unset means enabled.
	DelegationDisabled bool
	// Checkpoint is the periodic context checkpoint policy.
	Checkpoint CheckpointPolicy
	// SecurityClaim holds the config-derived authority levels
	// (security.allowlist_authority / trusted_authority / api_authority) used by
	// the claim resolver. Built once from core.Config at construction so the
	// operator's authority knobs actually govern runtime claim resolution instead
	// of the hardcoded defaults.
	SecurityClaim core.ClaimSecurityConfig
	// MemoryBudget is the memory a turn may retrieve and how the turn kind scales it (memory.turn_budget_tokens
	// and the factors after it).
	MemoryBudget tasksynth.RetrievalBudget
	// LessonRecall is the lesson block of operator turns (docs/design/dreaming-corrections.md).
	LessonRecall core.CorrectionCaptureSettings
	// TurnEnvelopes sizes each kind of turn envelope ([turn_envelopes]).
	TurnEnvelopes core.TurnEnvelopesConfig
	// ActiveContextBudget is the token budget for the active working-memory
	// fallback when full retrieval yields no context.
	ActiveContextBudget int
	// HistoryRehydrationMessages bounds how many recent persisted session
	// messages are reloaded when rebuilding conversation context.
	HistoryRehydrationMessages int

	// mu synchronizes live hot-reload updates to Settings and Roots on the owning
	// Pipeline without adding a new struct field to Pipeline (KOP-84). Nil-safe
	// for zero-value test structs constructed without NewPipeline.
	mu *sync.RWMutex
}

// InitLock initializes the hot-reload RWMutex for a constructed Pipeline.
func (s *Settings) InitLock() {
	if s.mu == nil {
		s.mu = &sync.RWMutex{}
	}
}

// RLock acquires the hot-reload read lock if initialized and returns an unlock func.
func (s *Settings) RLock() func() {
	if s == nil || s.mu == nil {
		return func() {}
	}
	s.mu.RLock()
	return s.mu.RUnlock
}

// Lock acquires the hot-reload write lock if initialized and returns an unlock func.
func (s *Settings) Lock() func() {
	if s == nil || s.mu == nil {
		return func() {}
	}
	s.mu.Lock()
	return s.mu.Unlock
}
