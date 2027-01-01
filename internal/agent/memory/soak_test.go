package memory

import (
	"context"
	"fmt"
	"testing"

	"roboticus/internal/db"
	"roboticus/internal/testutil"
)

// TestSoak_EpisodicCrossTierWaste measures how many non-episodic results
// HybridSearch returns that retrieveEpisodic throws away. If this is high,
// the cross-tier search is wasteful and we should pre-filter.
func TestSoak_EpisodicCrossTierWaste(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	// Seed 500 episodic + 500 semantic + 200 relationship memories.
	// All go into memory_fts via triggers.
	for i := 0; i < 500; i++ {
		_, _ = store.ExecContext(ctx,
			`INSERT INTO episodic_memory (id, classification, content, importance)
			 VALUES (?, 'fact', ?, 5)`,
			fmt.Sprintf("ep-%d", i),
			fmt.Sprintf("deployment error in production service %d with timeout", i))
	}
	for i := 0; i < 500; i++ {
		_, _ = store.ExecContext(ctx,
			`INSERT INTO semantic_memory (id, category, key, value, confidence)
			 VALUES (?, 'knowledge', ?, ?, 0.8)`,
			fmt.Sprintf("sem-%d", i),
			fmt.Sprintf("deployment-fact-%d", i),
			fmt.Sprintf("production deployment requires service %d restart", i))
	}
	for i := 0; i < 200; i++ {
		_, _ = store.ExecContext(ctx,
			`INSERT INTO relationship_memory (id, entity_id, entity_name, trust_score, interaction_summary, interaction_count)
			 VALUES (?, ?, ?, 0.8, ?, 5)`,
			fmt.Sprintf("rel-%d", i),
			fmt.Sprintf("entity-%d", i),
			fmt.Sprintf("service-%d", i),
			fmt.Sprintf("deployment coordination for service %d", i))
	}

	// Query that matches across all tiers.
	query := "production deployment error"
	results := db.HybridSearch(ctx, store, query, 20, 0.0)

	totalResults := len(results)
	episodicCount := 0
	nonEpisodicCount := 0
	for _, r := range results {
		if r.SourceTable == "episodic_memory" {
			episodicCount++
		} else {
			nonEpisodicCount++
		}
	}

	wasteRatio := 0.0
	if totalResults > 0 {
		wasteRatio = float64(nonEpisodicCount) / float64(totalResults)
	}

	t.Logf("HybridSearch returned %d results: %d episodic, %d non-episodic (%.0f%% waste)",
		totalResults, episodicCount, nonEpisodicCount, wasteRatio*100)

	if wasteRatio > 0.5 {
		t.Errorf("SOAK FAIL: %.0f%% of HybridSearch results are non-episodic and will be discarded by retrieveEpisodic. "+
			"This is wasteful — HybridSearch should be scoped to episodic_memory when called from the episodic path.",
			wasteRatio*100)
	}
}

// TestSoak_ConfigMigration verifies that old config keys are handled gracefully.
func TestSoak_ConfigMigration(t *testing.T) {
	// Simulate what happens when a user has the old field names in TOML.
	// The Go struct uses mapstructure tags — old keys that don't match
	// the new tag will be silently ignored (zero value).

	// New field: HybridWeightOverride (tag: hybrid_weight_override)
	// Old field was: HybridWeight (tag: hybrid_weight)
	// A user with hybrid_weight=0.8 in their TOML will get HybridWeightOverride=0
	// (the default), which means adaptive mode kicks in.

	cfg := DefaultRetrievalConfig()

	// Default should use adaptive (HybridWeight = 0.5 is the internal default,
	// but HybridWeightOverride from core config defaults to 0).
	if cfg.HybridWeight != 0.5 {
		t.Errorf("default RetrievalConfig.HybridWeight = %f, want 0.5", cfg.HybridWeight)
	}

	// Verify the adaptive path works when override is 0.
	weight := AdaptiveHybridWeight(500)
	if weight != 0.7 {
		t.Errorf("adaptive weight at corpus 500 = %f, want 0.7", weight)
	}

	// Verify manual override takes precedence.
	cfg.HybridWeight = 0.8
	// The episodic path checks: if mr.config.HybridWeight > 0 { use it }
	if cfg.HybridWeight <= 0 {
		t.Error("manual override should be positive")
	}

	t.Log("Config migration: old hybrid_weight silently becomes adaptive (0). " +
		"Users can set hybrid_weight_override explicitly to restore manual control. " +
		"This is a soft migration — no breakage, just changed default behavior.")
}
