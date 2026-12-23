package core

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestMemoryCurationConfig_DefaultsAndOverrides(t *testing.T) {
	def := DefaultMemoryCurationSettings()
	if def.MinInterval != time.Hour {
		t.Errorf("MinInterval = %v, want 1h", def.MinInterval)
	}
	if def.DedupJaccardThreshold != 0.85 || def.DedupBatchCap != 500 {
		t.Errorf("dedup defaults = (%.2f, %d), want (0.85, 500)", def.DedupJaccardThreshold, def.DedupBatchCap)
	}
	if def.MinPromotionGroup != 3 || def.MaxDistillPerRun != 5 || def.PruneEpisodicAgeDays != 30 {
		t.Errorf("unexpected defaults: %+v", def)
	}

	custom := (MemoryCurationConfig{
		MinIntervalMinutes:     15,
		DedupBatchCap:          100,
		ImportanceDecayAgeDays: 14,
	}).Settings()
	if custom.MinInterval != 15*time.Minute {
		t.Errorf("custom MinInterval = %v, want 15m", custom.MinInterval)
	}
	if custom.DedupBatchCap != 100 || custom.ImportanceDecayAgeDays != 14 {
		t.Errorf("custom overrides not applied: %+v", custom)
	}
	// Unset keys still resolve to defaults.
	if custom.PruneEpisodicAgeDays != DefaultCurationPruneEpisodicAgeDays {
		t.Errorf("unset PruneEpisodicAgeDays = %d, want %d", custom.PruneEpisodicAgeDays, DefaultCurationPruneEpisodicAgeDays)
	}
}

func TestMemoryCurationConfig_RejectsNegativeValues(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Memory.Curation.DedupBatchCap = -1
	err := cfg.validateMemoryRetrieval()
	if !errors.Is(err, ErrConfig) || !strings.Contains(err.Error(), "memory.curation.dedup_batch_cap") {
		t.Fatalf("expected ErrConfig mentioning memory.curation.dedup_batch_cap, got %v", err)
	}

	cfg2 := DefaultConfig()
	cfg2.Memory.Curation.DedupJaccardThreshold = -0.1
	err2 := cfg2.validateMemoryRetrieval()
	if !errors.Is(err2, ErrConfig) || !strings.Contains(err2.Error(), "memory.curation.dedup_jaccard_threshold") {
		t.Fatalf("expected ErrConfig mentioning memory.curation.dedup_jaccard_threshold, got %v", err2)
	}
}
