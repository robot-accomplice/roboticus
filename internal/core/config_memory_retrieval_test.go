package core

import (
	"errors"
	"testing"
)

// WHY. The memory retrieval limits are the operator's policy (the turn budget moved recall from 67
// to 77 of 117 cases). An unset key must keep today's behaviour, a set key must win, and a negative
// key must fail at load instead of silently retrieving nothing.
func TestMemoryRetrievalSettings_UnsetIsDefaultSetWins(t *testing.T) {
	d := MemoryConfig{}.RetrievalSettings()
	if d.TurnBudgetTokens != DefaultMemoryTurnBudgetTokens || d.CandidateLimit != DefaultMemoryCandidateLimit || d.RRFK != DefaultMemoryRRFK {
		t.Fatalf("unset keys must resolve to the defaults, got %+v", d)
	}
	s := MemoryConfig{TurnBudgetTokens: 8192, CandidateLimit: 40, ComplexBudgetFactor: 1.5}.RetrievalSettings()
	if s.TurnBudgetTokens != 8192 || s.CandidateLimit != 40 || s.ComplexBudgetFactor != 1.5 {
		t.Fatalf("a set key must win over its default, got %+v", s)
	}
}

func TestMemoryRetrievalSettings_NegativeIsRejected(t *testing.T) {
	c := DefaultConfig()
	c.Memory.TurnBudgetTokens = -1
	if err := c.validateMemoryRetrieval(); !errors.Is(err, ErrConfig) {
		t.Fatalf("a negative memory.turn_budget_tokens must be a config error, got %v", err)
	}
}
