package core

import (
	"fmt"
	"time"
)

// MemoryCurationConfig holds the operator-configurable tunables for the
// background memory curation pipeline ([memory.curation]). Every field uses
// 0 = built-in default; negative values are rejected by config validation (#35).
type MemoryCurationConfig struct {
	MinIntervalMinutes             int     `json:"min_interval_minutes" toml:"min_interval_minutes" mapstructure:"min_interval_minutes"`
	DedupJaccardThreshold          float64 `json:"dedup_jaccard_threshold" toml:"dedup_jaccard_threshold" mapstructure:"dedup_jaccard_threshold"`
	DedupBatchCap                  int     `json:"dedup_batch_cap" toml:"dedup_batch_cap" mapstructure:"dedup_batch_cap"`
	PromotionGroupThreshold        float64 `json:"promotion_group_threshold" toml:"promotion_group_threshold" mapstructure:"promotion_group_threshold"`
	MinPromotionGroup              int     `json:"min_promotion_group" toml:"min_promotion_group" mapstructure:"min_promotion_group"`
	MaxDistillPerRun               int     `json:"max_distill_per_run" toml:"max_distill_per_run" mapstructure:"max_distill_per_run"`
	MinDistillSupport              int     `json:"min_distill_support" toml:"min_distill_support" mapstructure:"min_distill_support"`
	MinFixPatternSupport           int     `json:"min_fix_pattern_support" toml:"min_fix_pattern_support" mapstructure:"min_fix_pattern_support"`
	MinRelationDistillSupport      int     `json:"min_relation_distill_support" toml:"min_relation_distill_support" mapstructure:"min_relation_distill_support"`
	DistilledRelationConfidenceCap float64 `json:"distilled_relation_confidence_cap" toml:"distilled_relation_confidence_cap" mapstructure:"distilled_relation_confidence_cap"`
	MinToolEfficacySupport         int     `json:"min_tool_efficacy_support" toml:"min_tool_efficacy_support" mapstructure:"min_tool_efficacy_support"`
	ToolEfficacyClusterThreshold   float64 `json:"tool_efficacy_cluster_threshold" toml:"tool_efficacy_cluster_threshold" mapstructure:"tool_efficacy_cluster_threshold"`
	ContradictionScanLimit         int     `json:"contradiction_scan_limit" toml:"contradiction_scan_limit" mapstructure:"contradiction_scan_limit"`
	ContradictionPeerLimit         int     `json:"contradiction_peer_limit" toml:"contradiction_peer_limit" mapstructure:"contradiction_peer_limit"`
	ContradictionSubjectThreshold  float64 `json:"contradiction_subject_threshold" toml:"contradiction_subject_threshold" mapstructure:"contradiction_subject_threshold"`
	ContradictionCosineThreshold   float64 `json:"contradiction_cosine_threshold" toml:"contradiction_cosine_threshold" mapstructure:"contradiction_cosine_threshold"`
	SubjectWordCount               int     `json:"subject_word_count" toml:"subject_word_count" mapstructure:"subject_word_count"`
	ImportanceDecayAgeDays         int     `json:"importance_decay_age_days" toml:"importance_decay_age_days" mapstructure:"importance_decay_age_days"`
	PruneSemanticConfidence        float64 `json:"prune_semantic_confidence" toml:"prune_semantic_confidence" mapstructure:"prune_semantic_confidence"`
	PruneEpisodicAgeDays           int     `json:"prune_episodic_age_days" toml:"prune_episodic_age_days" mapstructure:"prune_episodic_age_days"`
	ObsidianStaleDays              int     `json:"obsidian_stale_days" toml:"obsidian_stale_days" mapstructure:"obsidian_stale_days"`
	TierSyncDemotedConfidence      float64 `json:"tier_sync_demoted_confidence" toml:"tier_sync_demoted_confidence" mapstructure:"tier_sync_demoted_confidence"`
	TierSyncBoostStep              float64 `json:"tier_sync_boost_step" toml:"tier_sync_boost_step" mapstructure:"tier_sync_boost_step"`
	TierSyncBoostMinConfidence     float64 `json:"tier_sync_boost_min_confidence" toml:"tier_sync_boost_min_confidence" mapstructure:"tier_sync_boost_min_confidence"`
	TierSyncBoostAgeDays           int     `json:"tier_sync_boost_age_days" toml:"tier_sync_boost_age_days" mapstructure:"tier_sync_boost_age_days"`
}

// Defaults for [memory.curation]. These preserve the historical literals moved
// out of internal/agent/memory (#35).
const (
	DefaultCurationMinIntervalMinutes             = 60
	DefaultCurationDedupJaccardThreshold          = 0.85
	DefaultCurationDedupBatchCap                  = 500
	DefaultCurationPromotionGroupThreshold        = 0.5
	DefaultCurationMinPromotionGroup              = 3
	DefaultCurationMaxDistillPerRun               = 5
	DefaultCurationMinDistillSupport              = 3
	DefaultCurationMinFixPatternSupport           = 2
	DefaultCurationMinRelationDistillSupport      = 3
	DefaultCurationDistilledRelationConfidenceCap = 0.9
	DefaultCurationMinToolEfficacySupport         = 3
	DefaultCurationToolEfficacyClusterThreshold   = 0.82
	DefaultCurationContradictionScanLimit         = 50
	DefaultCurationContradictionPeerLimit         = 20
	DefaultCurationContradictionSubjectThreshold  = 0.5
	DefaultCurationContradictionCosineThreshold   = 0.7
	DefaultCurationSubjectWordCount               = 5
	DefaultCurationImportanceDecayAgeDays         = 7
	DefaultCurationPruneSemanticConfidence        = 0.15
	DefaultCurationPruneEpisodicAgeDays           = 30
	DefaultCurationObsidianStaleDays              = 7
	DefaultCurationTierSyncDemotedConfidence      = 0.1
	DefaultCurationTierSyncBoostStep              = 0.1
	DefaultCurationTierSyncBoostMinConfidence     = 0.7
	DefaultCurationTierSyncBoostAgeDays           = 1
)

// CurationSettings is MemoryCurationConfig with every 0 = default key resolved.
type CurationSettings struct {
	MinInterval                    time.Duration
	DedupJaccardThreshold          float64
	DedupBatchCap                  int
	PromotionGroupThreshold        float64
	MinPromotionGroup              int
	MaxDistillPerRun               int
	MinDistillSupport              int
	MinFixPatternSupport           int
	MinRelationDistillSupport      int
	DistilledRelationConfidenceCap float64
	MinToolEfficacySupport         int
	ToolEfficacyClusterThreshold   float64
	ContradictionScanLimit         int
	ContradictionPeerLimit         int
	ContradictionSubjectThreshold  float64
	ContradictionCosineThreshold   float64
	SubjectWordCount               int
	ImportanceDecayAgeDays         int
	PruneSemanticConfidence        float64
	PruneEpisodicAgeDays           int
	ObsidianStaleDays              int
	TierSyncDemotedConfidence      float64
	TierSyncBoostStep              float64
	TierSyncBoostMinConfidence     float64
	TierSyncBoostAgeDays           int
}

// Settings resolves every 0 = default key of MemoryCurationConfig in one place.
func (c MemoryCurationConfig) Settings() CurationSettings {
	return CurationSettings{
		MinInterval:                    time.Duration(orDefault(c.MinIntervalMinutes, DefaultCurationMinIntervalMinutes)) * time.Minute,
		DedupJaccardThreshold:          orDefault(c.DedupJaccardThreshold, DefaultCurationDedupJaccardThreshold),
		DedupBatchCap:                  orDefault(c.DedupBatchCap, DefaultCurationDedupBatchCap),
		PromotionGroupThreshold:        orDefault(c.PromotionGroupThreshold, DefaultCurationPromotionGroupThreshold),
		MinPromotionGroup:              orDefault(c.MinPromotionGroup, DefaultCurationMinPromotionGroup),
		MaxDistillPerRun:               orDefault(c.MaxDistillPerRun, DefaultCurationMaxDistillPerRun),
		MinDistillSupport:              orDefault(c.MinDistillSupport, DefaultCurationMinDistillSupport),
		MinFixPatternSupport:           orDefault(c.MinFixPatternSupport, DefaultCurationMinFixPatternSupport),
		MinRelationDistillSupport:      orDefault(c.MinRelationDistillSupport, DefaultCurationMinRelationDistillSupport),
		DistilledRelationConfidenceCap: orDefault(c.DistilledRelationConfidenceCap, DefaultCurationDistilledRelationConfidenceCap),
		MinToolEfficacySupport:         orDefault(c.MinToolEfficacySupport, DefaultCurationMinToolEfficacySupport),
		ToolEfficacyClusterThreshold:   orDefault(c.ToolEfficacyClusterThreshold, DefaultCurationToolEfficacyClusterThreshold),
		ContradictionScanLimit:         orDefault(c.ContradictionScanLimit, DefaultCurationContradictionScanLimit),
		ContradictionPeerLimit:         orDefault(c.ContradictionPeerLimit, DefaultCurationContradictionPeerLimit),
		ContradictionSubjectThreshold:  orDefault(c.ContradictionSubjectThreshold, DefaultCurationContradictionSubjectThreshold),
		ContradictionCosineThreshold:   orDefault(c.ContradictionCosineThreshold, DefaultCurationContradictionCosineThreshold),
		SubjectWordCount:               orDefault(c.SubjectWordCount, DefaultCurationSubjectWordCount),
		ImportanceDecayAgeDays:         orDefault(c.ImportanceDecayAgeDays, DefaultCurationImportanceDecayAgeDays),
		PruneSemanticConfidence:        orDefault(c.PruneSemanticConfidence, DefaultCurationPruneSemanticConfidence),
		PruneEpisodicAgeDays:           orDefault(c.PruneEpisodicAgeDays, DefaultCurationPruneEpisodicAgeDays),
		ObsidianStaleDays:              orDefault(c.ObsidianStaleDays, DefaultCurationObsidianStaleDays),
		TierSyncDemotedConfidence:      orDefault(c.TierSyncDemotedConfidence, DefaultCurationTierSyncDemotedConfidence),
		TierSyncBoostStep:              orDefault(c.TierSyncBoostStep, DefaultCurationTierSyncBoostStep),
		TierSyncBoostMinConfidence:     orDefault(c.TierSyncBoostMinConfidence, DefaultCurationTierSyncBoostMinConfidence),
		TierSyncBoostAgeDays:           orDefault(c.TierSyncBoostAgeDays, DefaultCurationTierSyncBoostAgeDays),
	}
}

// DefaultMemoryCurationSettings returns the resolved defaults for an unset [memory.curation].
func DefaultMemoryCurationSettings() CurationSettings {
	return MemoryCurationConfig{}.Settings()
}

func (c MemoryCurationConfig) validate() error {
	for _, k := range []struct {
		name string
		v    float64
	}{
		{"curation.min_interval_minutes", float64(c.MinIntervalMinutes)},
		{"curation.dedup_jaccard_threshold", c.DedupJaccardThreshold},
		{"curation.dedup_batch_cap", float64(c.DedupBatchCap)},
		{"curation.promotion_group_threshold", c.PromotionGroupThreshold},
		{"curation.min_promotion_group", float64(c.MinPromotionGroup)},
		{"curation.max_distill_per_run", float64(c.MaxDistillPerRun)},
		{"curation.min_distill_support", float64(c.MinDistillSupport)},
		{"curation.min_fix_pattern_support", float64(c.MinFixPatternSupport)},
		{"curation.min_relation_distill_support", float64(c.MinRelationDistillSupport)},
		{"curation.distilled_relation_confidence_cap", c.DistilledRelationConfidenceCap},
		{"curation.min_tool_efficacy_support", float64(c.MinToolEfficacySupport)},
		{"curation.tool_efficacy_cluster_threshold", c.ToolEfficacyClusterThreshold},
		{"curation.contradiction_scan_limit", float64(c.ContradictionScanLimit)},
		{"curation.contradiction_peer_limit", float64(c.ContradictionPeerLimit)},
		{"curation.contradiction_subject_threshold", c.ContradictionSubjectThreshold},
		{"curation.contradiction_cosine_threshold", c.ContradictionCosineThreshold},
		{"curation.subject_word_count", float64(c.SubjectWordCount)},
		{"curation.importance_decay_age_days", float64(c.ImportanceDecayAgeDays)},
		{"curation.prune_semantic_confidence", c.PruneSemanticConfidence},
		{"curation.prune_episodic_age_days", float64(c.PruneEpisodicAgeDays)},
		{"curation.obsidian_stale_days", float64(c.ObsidianStaleDays)},
		{"curation.tier_sync_demoted_confidence", c.TierSyncDemotedConfidence},
		{"curation.tier_sync_boost_step", c.TierSyncBoostStep},
		{"curation.tier_sync_boost_min_confidence", c.TierSyncBoostMinConfidence},
		{"curation.tier_sync_boost_age_days", float64(c.TierSyncBoostAgeDays)},
	} {
		if k.v < 0 {
			return fmt.Errorf("%w: memory.%s must be 0 (auto) or positive, got %v", ErrConfig, k.name, k.v)
		}
	}
	return nil
}
