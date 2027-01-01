package daemon

import (
	"testing"

	"roboticus/internal/core"
)

func TestMemoryBudgetsFromConfig_MapsAllConfiguredTiers(t *testing.T) {
	cfg := core.DefaultConfig()
	got := memoryBudgetsFromConfig(cfg.Memory)
	want := map[string]float64{
		"working_memory":      cfg.Memory.WorkingBudget,
		"episodic_memory":     cfg.Memory.EpisodicBudget,
		"semantic_memory":     cfg.Memory.SemanticBudget,
		"procedural_memory":   cfg.Memory.ProceduralBudget,
		"relationship_memory": cfg.Memory.RelationshipBudget,
	}
	for tier, w := range want {
		if got[tier] != w {
			t.Errorf("tier %q budget = %v, want %v", tier, got[tier], w)
		}
		if got[tier] <= 0 {
			t.Errorf("default tier %q budget should be positive, got %v", tier, got[tier])
		}
	}
}
