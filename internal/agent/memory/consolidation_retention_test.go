package memory

import (
	"context"
	"math"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/testutil"
)

func retentionFloatPtr(v float64) *float64 { return &v }

func decayConfidence(t *testing.T, p *ConsolidationPipeline, seed map[string]string) map[string]float64 {
	ctx := context.Background()
	t.Helper()
	store := testutil.TempStore(t)
	for rowID, category := range seed {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO semantic_memory (id, category, key, value, confidence, memory_state, created_at, updated_at)
			 VALUES (?, ?, ?, 'v', 0.8, 'active', datetime('now','-10 days'), datetime('now','-10 days'))`,
			rowID, category, "key-"+rowID); err != nil {
			t.Fatal(err)
		}
	}
	p.phaseConfidenceDecay(ctx, store)
	out := map[string]float64{}
	for rowID := range seed {
		var c float64
		if err := store.QueryRowContext(ctx, `SELECT confidence FROM semantic_memory WHERE id = ?`, rowID).Scan(&c); err != nil {
			t.Fatal(err)
		}
		out[rowID] = c
	}
	return out
}

// With no retention config the pass applies the historical 0.995 multiplier. Pins the defaults
// so the move from constants to config cannot change behaviour for an operator who sets nothing.
func TestConfidenceDecay_DefaultsUnchanged(t *testing.T) {
	got := decayConfidence(t, NewConsolidationPipeline(), map[string]string{"a": "note"})
	if math.Abs(got["a"]-0.8*0.995) > 1e-9 {
		t.Fatalf("confidence = %v, want %v", got["a"], 0.8*0.995)
	}
}

// An app pins project decisions so they never age out: decay_factor=1.0 on the "decision"
// category leaves its confidence unchanged while other categories still decay.
func TestConfidenceDecay_OverrideFactorPerCategory(t *testing.T) {
	cfg := core.DefaultMemoryRetention()
	cfg.Overrides = []core.MemoryRetentionOverride{
		{Tier: core.MemoryTierSemantic.String(), Category: "decision", DecayFactor: retentionFloatPtr(1.0)},
		// An episodic override must never affect semantic decay.
		{Tier: core.MemoryTierEpisodic.String(), Category: "note", StaleDays: nil},
	}
	p := NewConsolidationPipeline()
	p.Retention = &cfg
	got := decayConfidence(t, p, map[string]string{"pinned": "decision", "other": "note"})
	if got["pinned"] != 0.8 {
		t.Errorf("pinned confidence = %v, want 0.8 unchanged", got["pinned"])
	}
	if math.Abs(got["other"]-0.8*0.995) > 1e-9 {
		t.Errorf("other confidence = %v, want %v", got["other"], 0.8*0.995)
	}
}

// A per-category floor stops decay at that floor, not at the global one.
func TestConfidenceDecay_OverrideFloorPerCategory(t *testing.T) {
	cfg := core.DefaultMemoryRetention()
	cfg.Overrides = []core.MemoryRetentionOverride{
		{Tier: core.MemoryTierSemantic.String(), Category: "decision", DecayFactor: retentionFloatPtr(0.5), DecayFloor: retentionFloatPtr(0.7)},
	}
	p := NewConsolidationPipeline()
	p.Retention = &cfg
	got := decayConfidence(t, p, map[string]string{"pinned": "decision"})
	if got["pinned"] != 0.7 {
		t.Errorf("confidence = %v, want clamped to floor 0.7", got["pinned"])
	}
}
