package core

import (
	"fmt"
	"time"
)

// MemoryCurationConfig holds the operator-configurable tunables for the
// background memory curation pipeline ([memory.curation]). Every field uses
// 0 = built-in default; negative values are rejected by config validation (#35).
type MemoryCurationConfig struct {
	// MinIntervalMinutes sets the minimum minutes between curation runs (0 = DefaultCurationMinIntervalMinutes).
	MinIntervalMinutes int `json:"min_interval_minutes" toml:"min_interval_minutes" mapstructure:"min_interval_minutes"`
	// DedupJaccardThreshold sets the Jaccard similarity floor for deduplicating memories (0 = DefaultCurationDedupJaccardThreshold).
	DedupJaccardThreshold float64 `json:"dedup_jaccard_threshold" toml:"dedup_jaccard_threshold" mapstructure:"dedup_jaccard_threshold"`
	// DedupBatchCap bounds how many memories one deduplication pass compares (0 = DefaultCurationDedupBatchCap).
	DedupBatchCap int `json:"dedup_batch_cap" toml:"dedup_batch_cap" mapstructure:"dedup_batch_cap"`
	// PromotionGroupThreshold sets the similarity floor for grouping episodic entries for promotion (0 = DefaultCurationPromotionGroupThreshold).
	PromotionGroupThreshold float64 `json:"promotion_group_threshold" toml:"promotion_group_threshold" mapstructure:"promotion_group_threshold"`
	// MinPromotionGroup sets the minimum group size required before promoting episodic memories (0 = DefaultCurationMinPromotionGroup).
	MinPromotionGroup int `json:"min_promotion_group" toml:"min_promotion_group" mapstructure:"min_promotion_group"`
	// MaxDistillPerRun caps how many distilled memories one curation pass writes (0 = DefaultCurationMaxDistillPerRun).
	MaxDistillPerRun int `json:"max_distill_per_run" toml:"max_distill_per_run" mapstructure:"max_distill_per_run"`
	// MaxDistillEventChars caps each event entry passed to memory distillation in runes (0 = DefaultCurationMaxDistillEventChars).
	MaxDistillEventChars int `json:"max_distill_event_chars" toml:"max_distill_event_chars" mapstructure:"max_distill_event_chars"`
	// MinDistillSupport sets the minimum supporting episodes required to distill a semantic memory (0 = DefaultCurationMinDistillSupport).
	MinDistillSupport int `json:"min_distill_support" toml:"min_distill_support" mapstructure:"min_distill_support"`
	// MinFixPatternSupport sets the minimum occurrences required to distill a fix pattern (0 = DefaultCurationMinFixPatternSupport).
	MinFixPatternSupport int `json:"min_fix_pattern_support" toml:"min_fix_pattern_support" mapstructure:"min_fix_pattern_support"`
	// MinRelationDistillSupport sets the minimum co-mentions required to distill a relationship fact (0 = DefaultCurationMinRelationDistillSupport).
	MinRelationDistillSupport int `json:"min_relation_distill_support" toml:"min_relation_distill_support" mapstructure:"min_relation_distill_support"`
	// DistilledRelationConfidenceCap caps confidence on distilled relationship entries (0 = DefaultCurationDistilledRelationConfidenceCap).
	DistilledRelationConfidenceCap float64 `json:"distilled_relation_confidence_cap" toml:"distilled_relation_confidence_cap" mapstructure:"distilled_relation_confidence_cap"`
	// MinToolEfficacySupport sets the minimum runs required to distill a tool-efficacy insight (0 = DefaultCurationMinToolEfficacySupport).
	MinToolEfficacySupport int `json:"min_tool_efficacy_support" toml:"min_tool_efficacy_support" mapstructure:"min_tool_efficacy_support"`
	// ToolEfficacyClusterThreshold sets the similarity floor for clustering tool-efficacy outcomes (0 = DefaultCurationToolEfficacyClusterThreshold).
	ToolEfficacyClusterThreshold float64 `json:"tool_efficacy_cluster_threshold" toml:"tool_efficacy_cluster_threshold" mapstructure:"tool_efficacy_cluster_threshold"`
	// ContradictionScanLimit caps how many recent memories are scanned for contradictions per run (0 = DefaultCurationContradictionScanLimit).
	ContradictionScanLimit int `json:"contradiction_scan_limit" toml:"contradiction_scan_limit" mapstructure:"contradiction_scan_limit"`
	// ContradictionPeerLimit caps peer memories compared against each candidate during contradiction checks (0 = DefaultCurationContradictionPeerLimit).
	ContradictionPeerLimit int `json:"contradiction_peer_limit" toml:"contradiction_peer_limit" mapstructure:"contradiction_peer_limit"`
	// ContradictionSubjectThreshold sets the subject-overlap floor for contradiction pairing (0 = DefaultCurationContradictionSubjectThreshold).
	ContradictionSubjectThreshold float64 `json:"contradiction_subject_threshold" toml:"contradiction_subject_threshold" mapstructure:"contradiction_subject_threshold"`
	// ContradictionCosineThreshold sets the embedding cosine floor for contradiction checks (0 = DefaultCurationContradictionCosineThreshold).
	ContradictionCosineThreshold float64 `json:"contradiction_cosine_threshold" toml:"contradiction_cosine_threshold" mapstructure:"contradiction_cosine_threshold"`
	// SubjectWordCount sets how many leading content words form a memory's subject signature (0 = DefaultCurationSubjectWordCount).
	SubjectWordCount int `json:"subject_word_count" toml:"subject_word_count" mapstructure:"subject_word_count"`
	// ImportanceDecayAgeDays sets the age in days after which unused memory importance decays (0 = DefaultCurationImportanceDecayAgeDays).
	ImportanceDecayAgeDays int `json:"importance_decay_age_days" toml:"importance_decay_age_days" mapstructure:"importance_decay_age_days"`
	// PruneSemanticConfidence sets the confidence ceiling below which stale semantic memories are pruned (0 = DefaultCurationPruneSemanticConfidence).
	PruneSemanticConfidence float64 `json:"prune_semantic_confidence" toml:"prune_semantic_confidence" mapstructure:"prune_semantic_confidence"`
	// PruneEpisodicAgeDays sets the age in days after which low-value episodic memories are pruned (0 = DefaultCurationPruneEpisodicAgeDays).
	PruneEpisodicAgeDays int `json:"prune_episodic_age_days" toml:"prune_episodic_age_days" mapstructure:"prune_episodic_age_days"`
	// ObsidianStaleDays sets the age in days after which unrefreshed Obsidian vault links are treated as stale (0 = DefaultCurationObsidianStaleDays).
	ObsidianStaleDays int `json:"obsidian_stale_days" toml:"obsidian_stale_days" mapstructure:"obsidian_stale_days"`
	// TierSyncDemotedConfidence sets the confidence floor assigned when a memory is demoted during tier sync (0 = DefaultCurationTierSyncDemotedConfidence).
	TierSyncDemotedConfidence float64 `json:"tier_sync_demoted_confidence" toml:"tier_sync_demoted_confidence" mapstructure:"tier_sync_demoted_confidence"`
	// TierSyncBoostStep sets the confidence increment applied when a memory is reinforced during tier sync (0 = DefaultCurationTierSyncBoostStep).
	TierSyncBoostStep float64 `json:"tier_sync_boost_step" toml:"tier_sync_boost_step" mapstructure:"tier_sync_boost_step"`
	// TierSyncBoostMinConfidence sets the minimum confidence eligible for tier-sync boosting (0 = DefaultCurationTierSyncBoostMinConfidence).
	TierSyncBoostMinConfidence float64 `json:"tier_sync_boost_min_confidence" toml:"tier_sync_boost_min_confidence" mapstructure:"tier_sync_boost_min_confidence"`
	// TierSyncBoostAgeDays sets the minimum age in days before a memory is eligible for tier-sync boosting (0 = DefaultCurationTierSyncBoostAgeDays).
	TierSyncBoostAgeDays int `json:"tier_sync_boost_age_days" toml:"tier_sync_boost_age_days" mapstructure:"tier_sync_boost_age_days"`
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
	DefaultCurationMaxDistillEventChars           = 400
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
	MaxDistillEventChars           int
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
		MaxDistillEventChars:           orDefault(c.MaxDistillEventChars, DefaultCurationMaxDistillEventChars),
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
		{"curation.max_distill_event_chars", float64(c.MaxDistillEventChars)},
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
