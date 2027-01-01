package core

import (
	"fmt"
	"strings"
	"time"
)

// MemoryRetentionConfig holds the memory lifecycle thresholds: confidence decay, the cold window
// (active to stale) and the stale window (stale to deleted). The defaults are the values that were
// hard-coded before KOP-286, so an unset section changes nothing.
//
// A days value of 0 DISABLES that rule: nothing is demoted (cold_days) or pruned (stale_days). A
// misconfiguration then keeps memory instead of wiping it. Overrides let an app keep one category,
// such as its project decisions, from aging out while the rest keep the global rules.
type MemoryRetentionConfig struct {
	// DecayFactor is the per-consolidation-pass multiplier applied to semantic confidence. Must be in (0,1]; 1 means no decay.
	DecayFactor float64 `json:"decay_factor" toml:"decay_factor" mapstructure:"decay_factor"`
	// DecayFloor is the minimum semantic confidence that decay can reach. Must be in [0,1].
	DecayFloor float64 `json:"decay_floor" toml:"decay_floor" mapstructure:"decay_floor"`
	// ColdDays is how many days an active memory may go without being recalled or reinforced before it is demoted to stale. 0 = never demote.
	ColdDays int `json:"cold_days" toml:"cold_days" mapstructure:"cold_days"`
	// StaleDays is how many days a demoted memory is kept before it is deleted, counted from the demotion. 0 = never delete.
	StaleDays int `json:"stale_days" toml:"stale_days" mapstructure:"stale_days"`
	// Overrides replace the global values for one category. Each (tier, category) pair may appear once.
	Overrides []MemoryRetentionOverride `json:"override,omitempty" toml:"override" mapstructure:"override"`
}

// MemoryRetentionOverride replaces the global retention values for one memory category.
// A field left unset inherits the global value; an explicit 0 in a days field disables that rule.
type MemoryRetentionOverride struct {
	// Tier is "semantic" (matches semantic_memory.category) or "episodic" (matches episodic_memory.classification).
	Tier string `json:"tier" toml:"tier" mapstructure:"tier"`
	// Category is the category (semantic) or classification (episodic) this override applies to. Required.
	Category string `json:"category" toml:"category" mapstructure:"category"`
	// ColdDays overrides memory.retention.cold_days for this category. Unset inherits; 0 = never demote.
	ColdDays *int `json:"cold_days,omitempty" toml:"cold_days" mapstructure:"cold_days"`
	// StaleDays overrides memory.retention.stale_days for this category. Unset inherits; 0 = never delete.
	StaleDays *int `json:"stale_days,omitempty" toml:"stale_days" mapstructure:"stale_days"`
	// DecayFactor overrides memory.retention.decay_factor. Semantic tier only. Unset inherits.
	DecayFactor *float64 `json:"decay_factor,omitempty" toml:"decay_factor" mapstructure:"decay_factor"`
	// DecayFloor overrides memory.retention.decay_floor. Semantic tier only. Unset inherits.
	DecayFloor *float64 `json:"decay_floor,omitempty" toml:"decay_floor" mapstructure:"decay_floor"`
}

// OverridesForTier returns the overrides that target one tier, in config order.
func (r MemoryRetentionConfig) OverridesForTier(tier string) []MemoryRetentionOverride {
	var out []MemoryRetentionOverride
	for _, o := range r.Overrides {
		if o.Tier == tier {
			out = append(out, o)
		}
	}
	return out
}

// EffectiveColdDays is the cold window for the override, inheriting the global value when unset.
func (r MemoryRetentionConfig) EffectiveColdDays(o MemoryRetentionOverride) int {
	if o.ColdDays != nil {
		return *o.ColdDays
	}
	return r.ColdDays
}

// EffectiveStaleDays is the stale window for the override, inheriting the global value when unset.
func (r MemoryRetentionConfig) EffectiveStaleDays(o MemoryRetentionOverride) int {
	if o.StaleDays != nil {
		return *o.StaleDays
	}
	return r.StaleDays
}

// EffectiveDecay is the decay factor and floor for the override, inheriting each global value when unset.
func (r MemoryRetentionConfig) EffectiveDecay(o MemoryRetentionOverride) (factor, floor float64) {
	factor, floor = r.DecayFactor, r.DecayFloor
	if o.DecayFactor != nil {
		factor = *o.DecayFactor
	}
	if o.DecayFloor != nil {
		floor = *o.DecayFloor
	}
	return factor, floor
}

// validateMemoryRetention rejects values that would silently destroy or freeze memory.
func (c *Config) validateMemoryRetention() error {
	r := c.Memory.Retention
	if r.ColdDays < 0 || r.StaleDays < 0 {
		return retentionConfigError("cold_days and stale_days must not be negative (0 disables the rule)")
	}
	if !(r.DecayFactor > 0 && r.DecayFactor <= 1) {
		return retentionConfigError("decay_factor must be in (0,1], got %v", r.DecayFactor)
	}
	if r.DecayFloor < 0 || r.DecayFloor > 1 {
		return retentionConfigError("decay_floor must be in [0,1], got %v", r.DecayFloor)
	}
	seen := map[string]bool{}
	for i, o := range r.Overrides {
		if err := validateRetentionOverride(i, o, seen); err != nil {
			return err
		}
	}
	return nil
}

func retentionConfigError(format string, args ...any) error {
	return fmt.Errorf("%w: memory.retention: %s", ErrConfig, fmt.Sprintf(format, args...))
}

func validateRetentionOverride(i int, o MemoryRetentionOverride, seen map[string]bool) error {
	where := fmt.Sprintf("override[%d]", i)
	if o.Tier != MemoryTierSemantic.String() && o.Tier != MemoryTierEpisodic.String() {
		return retentionConfigError("%s: unknown tier %q (want %q or %q)", where, o.Tier, MemoryTierSemantic, MemoryTierEpisodic)
	}
	if strings.TrimSpace(o.Category) == "" {
		return retentionConfigError("%s: category must not be empty", where)
	}
	key := o.Tier + "/" + o.Category
	if seen[key] {
		return retentionConfigError("%s: duplicate override for %s", where, key)
	}
	seen[key] = true
	if o.ColdDays != nil && *o.ColdDays < 0 {
		return retentionConfigError("%s: cold_days must not be negative (0 disables the rule)", where)
	}
	if o.StaleDays != nil && *o.StaleDays < 0 {
		return retentionConfigError("%s: stale_days must not be negative (0 disables the rule)", where)
	}
	if o.Tier == MemoryTierEpisodic.String() && (o.DecayFactor != nil || o.DecayFloor != nil) {
		return retentionConfigError("%s: decay_factor and decay_floor apply to the semantic tier only, not episodic", where)
	}
	if o.DecayFactor != nil && !(*o.DecayFactor > 0 && *o.DecayFactor <= 1) {
		return retentionConfigError("%s: decay_factor must be in (0,1], got %v", where, *o.DecayFactor)
	}
	if o.DecayFloor != nil && (*o.DecayFloor < 0 || *o.DecayFloor > 1) {
		return retentionConfigError("%s: decay_floor must be in [0,1], got %v", where, *o.DecayFloor)
	}
	return nil
}

// MemoryCorrectionCaptureConfig sets the correction capture of idle memory curation
// (memory.correction_capture).
//
// WHY. A correction from the principal lived only in its session, so the agent could make the same
// mistake in a later session. Curation now writes a lesson for each correction and groups the lessons
// of the same mistake, so the repeat rate can be measured (scenario S1,
// docs/design/dreaming-corrections.md). Every key is 0 = the default.
type MemoryCorrectionCaptureConfig struct {
	// Disabled turns the step off. No lesson is written.
	Disabled bool `json:"disabled,omitempty" toml:"disabled" mapstructure:"disabled"`
	// UnitsPerRun is how many messages one curation run checks. 0 = DefaultCorrectionCaptureUnitsPerRun.
	UnitsPerRun int `json:"units_per_run" toml:"units_per_run" mapstructure:"units_per_run"`
	// MaxTokens caps the reply of one request. 0 = DefaultCorrectionCaptureMaxTokens.
	MaxTokens int `json:"max_tokens" toml:"max_tokens" mapstructure:"max_tokens"`
	// MaxAttempts is how often a message whose check failed or did not parse is tried again. A
	// request cancelled because a turn started is not an attempt. 0 = DefaultCorrectionCaptureMaxAttempts.
	MaxAttempts int `json:"max_attempts" toml:"max_attempts" mapstructure:"max_attempts"`
	// ReplyWindowMinutes is how long after an assistant reply a message can still correct it.
	// 0 = DefaultCorrectionCaptureReplyWindowMinutes.
	ReplyWindowMinutes int `json:"reply_window_minutes" toml:"reply_window_minutes" mapstructure:"reply_window_minutes"`
	// ContextMessages is how many earlier messages of that window go with the check.
	// 0 = DefaultCorrectionCaptureContextMessages.
	ContextMessages int `json:"context_messages" toml:"context_messages" mapstructure:"context_messages"`
	// ContextRunes cuts each message of the check. 0 = DefaultCorrectionCaptureContextRunes.
	ContextRunes int `json:"context_runes" toml:"context_runes" mapstructure:"context_runes"`
	// EchoMinChars is the shortest message that counts as a paste back when the assistant reply
	// before it contains it. 0 = DefaultCorrectionCaptureEchoMinChars.
	EchoMinChars int `json:"echo_min_chars" toml:"echo_min_chars" mapstructure:"echo_min_chars"`
	// MaxCandidates is how many earlier lessons one repeat request shows with a new lesson.
	// 0 = DefaultCorrectionCaptureMaxCandidates.
	MaxCandidates int `json:"max_candidates" toml:"max_candidates" mapstructure:"max_candidates"`
	// RecallDisabled stops lessons from reaching the turn. Curation still writes them.
	RecallDisabled bool `json:"recall_disabled,omitempty" toml:"recall_disabled" mapstructure:"recall_disabled"`
	// RecallTokens caps the lesson block of an operator turn. The block holds the newest lesson of
	// each group, the most repeated first, and drops the rest. 0 = DefaultCorrectionCaptureRecallTokens.
	RecallTokens int `json:"recall_tokens" toml:"recall_tokens" mapstructure:"recall_tokens"`
	// RecallGroups is how many lesson groups one turn reads before the token cap applies.
	// 0 = DefaultCorrectionCaptureRecallGroups.
	RecallGroups int `json:"recall_groups" toml:"recall_groups" mapstructure:"recall_groups"`
}

// Defaults of memory.correction_capture. The context values are those of the measurement.
const (
	DefaultCorrectionCaptureUnitsPerRun = 50
	// DefaultCorrectionCaptureMaxTokens: a detection is a JSON object of five one-line fields.
	DefaultCorrectionCaptureMaxTokens          = 300
	DefaultCorrectionCaptureMaxAttempts        = DefaultFactExtractionMaxAttempts
	DefaultCorrectionCaptureReplyWindowMinutes = 60
	DefaultCorrectionCaptureContextMessages    = 4
	DefaultCorrectionCaptureContextRunes       = 600
	// DefaultCorrectionCaptureEchoMinChars: shorter messages ("No", "OK") occur inside most replies.
	DefaultCorrectionCaptureEchoMinChars = 30
	// DefaultCorrectionCaptureMaxCandidates bounds one repeat request to about 2,000 tokens.
	DefaultCorrectionCaptureMaxCandidates = 40
	// DefaultCorrectionCaptureRecallTokens holds about 15 lessons of about 40 tokens each.
	DefaultCorrectionCaptureRecallTokens = 600
	// DefaultCorrectionCaptureRecallGroups bounds the read; the token cap usually binds first.
	DefaultCorrectionCaptureRecallGroups = 50
)

// CorrectionCaptureSettings is MemoryCorrectionCaptureConfig with every 0 = default key resolved.
type CorrectionCaptureSettings struct {
	Enabled         bool
	UnitsPerRun     int
	MaxTokens       int
	MaxAttempts     int
	ReplyWindow     time.Duration
	ContextMessages int
	ContextRunes    int
	EchoMinChars    int
	MaxCandidates   int
	// RecallTokens is 0 when recall is off.
	RecallTokens int
	RecallGroups int
}

// Settings resolves the defaults, so they live in one place.
func (c MemoryCorrectionCaptureConfig) Settings() CorrectionCaptureSettings {
	s := CorrectionCaptureSettings{
		Enabled:         !c.Disabled,
		UnitsPerRun:     orDefault(c.UnitsPerRun, DefaultCorrectionCaptureUnitsPerRun),
		MaxTokens:       orDefault(c.MaxTokens, DefaultCorrectionCaptureMaxTokens),
		MaxAttempts:     orDefault(c.MaxAttempts, DefaultCorrectionCaptureMaxAttempts),
		ReplyWindow:     time.Duration(orDefault(c.ReplyWindowMinutes, DefaultCorrectionCaptureReplyWindowMinutes)) * time.Minute,
		ContextMessages: orDefault(c.ContextMessages, DefaultCorrectionCaptureContextMessages),
		ContextRunes:    orDefault(c.ContextRunes, DefaultCorrectionCaptureContextRunes),
		EchoMinChars:    orDefault(c.EchoMinChars, DefaultCorrectionCaptureEchoMinChars),
		MaxCandidates:   orDefault(c.MaxCandidates, DefaultCorrectionCaptureMaxCandidates),
		RecallGroups:    orDefault(c.RecallGroups, DefaultCorrectionCaptureRecallGroups),
	}
	if !c.RecallDisabled {
		s.RecallTokens = orDefault(c.RecallTokens, DefaultCorrectionCaptureRecallTokens)
	}
	return s
}

// validate rejects a negative memory.correction_capture key; 0 means the default.
func (c MemoryCorrectionCaptureConfig) validate() error {
	for _, k := range []struct {
		name string
		v    int
	}{
		{"units_per_run", c.UnitsPerRun},
		{"max_tokens", c.MaxTokens},
		{"max_attempts", c.MaxAttempts},
		{"reply_window_minutes", c.ReplyWindowMinutes},
		{"context_messages", c.ContextMessages},
		{"context_runes", c.ContextRunes},
		{"echo_min_chars", c.EchoMinChars},
		{"max_candidates", c.MaxCandidates},
		{"recall_tokens", c.RecallTokens},
		{"recall_groups", c.RecallGroups},
	} {
		if k.v < 0 {
			return fmt.Errorf("%w: memory.correction_capture.%s must be 0 (auto) or positive, got %d", ErrConfig, k.name, k.v)
		}
	}
	return nil
}

// MemorySourceExtractionConfig sets source extraction in idle memory curation
// (memory.source_extraction).
//
// WHY. Fact extraction read only the principal's messages, so the facts in mail, web pages and
// other outside-author tool results never reached memory (dreaming plan F6, decision B). Curation
// now sends each chunk of such a result to the maintenance model and stores the facts it returns,
// each with its source (docs/design/dreaming-f6-sources.md). Every key is 0 = the default.
type MemorySourceExtractionConfig struct {
	// Disabled turns the step off. Curation then records why it did nothing.
	Disabled bool `json:"disabled,omitempty" toml:"disabled" mapstructure:"disabled"`
	// UnitsPerRun is how many chunks one curation run sends. 0 = DefaultSourceExtractionUnitsPerRun.
	UnitsPerRun int `json:"units_per_run" toml:"units_per_run" mapstructure:"units_per_run"`
	// MaxTokens caps the reply of one request. 0 = DefaultSourceExtractionMaxTokens.
	MaxTokens int `json:"max_tokens" toml:"max_tokens" mapstructure:"max_tokens"`
	// ChunkRunes is the length of one chunk of a tool result. 0 = DefaultSourceExtractionChunkRunes.
	ChunkRunes int `json:"chunk_runes" toml:"chunk_runes" mapstructure:"chunk_runes"`
	// MaxChunks is how many chunks of one tool result are sent; the record of a longer result says
	// how many chunks it had. 0 = DefaultSourceExtractionMaxChunks.
	MaxChunks int `json:"max_chunks" toml:"max_chunks" mapstructure:"max_chunks"`
	// RequestRunes cuts the principal's message that goes with each chunk.
	// 0 = DefaultFactExtractionContextRunes.
	RequestRunes int `json:"request_runes" toml:"request_runes" mapstructure:"request_runes"`
	// MaxAttempts is how often a chunk whose request failed or did not parse is tried again. A
	// request cancelled because a turn started is not an attempt. 0 = DefaultFactExtractionMaxAttempts.
	MaxAttempts int `json:"max_attempts" toml:"max_attempts" mapstructure:"max_attempts"`
	// SourceNameRunes cuts the source name the model gives for a fact (a sender and a date, or a
	// site). 0 = DefaultSourceExtractionSourceNameRunes.
	SourceNameRunes int `json:"source_name_runes" toml:"source_name_runes" mapstructure:"source_name_runes"`
	// MatchWordRunes is the shortest word of a fact that counts when curation checks whether the
	// fact came from the text or from the principal's request. 0 = DefaultSourceExtractionMatchWordRunes.
	MatchWordRunes int `json:"match_word_runes" toml:"match_word_runes" mapstructure:"match_word_runes"`
	// EchoMinWords is the shortest run of the principal's request words, in the request's order,
	// that counts as the text repeating the request (a search page shows its own query). Curation
	// reads such a run as the request, not as the text. 0 = DefaultSourceExtractionEchoMinWords.
	EchoMinWords int `json:"echo_min_words" toml:"echo_min_words" mapstructure:"echo_min_words"`
}

// Defaults of memory.source_extraction.
const (
	DefaultSourceExtractionUnitsPerRun = 50
	// DefaultSourceExtractionMaxTokens is twice the principal cap (DefaultFactExtractionMaxTokens).
	// A source chunk is four times a principal unit and states more facts: on the 2026-12-17 store
	// copy, 64 of 512 replies stopped at 1,024 tokens. A parsed reply averaged about 170 tokens, so
	// the cap costs time only on the chunks that need it.
	DefaultSourceExtractionMaxTokens = 2048
	// DefaultSourceExtractionChunkRunes is about 1,500 tokens: four times the principal unit, still a
	// small request next to a chat prompt.
	DefaultSourceExtractionChunkRunes = 6000
	// DefaultSourceExtractionMaxChunks covers 384,000 runes of one result. The longest measured
	// result (a 7-day mailbox listing) was 263,845.
	DefaultSourceExtractionMaxChunks = 64
	// DefaultSourceExtractionSourceNameRunes fits a sender, a subject and a date.
	DefaultSourceExtractionSourceNameRunes = 120
	// DefaultSourceExtractionMatchWordRunes skips short words ("the", "on"), which match any text.
	DefaultSourceExtractionMatchWordRunes = 4
	// DefaultSourceExtractionEchoMinWords is two request words in a row, in the request's order.
	// One word alone is not an echo: a page about Madeira names Madeira.
	DefaultSourceExtractionEchoMinWords = 2
)

// SourceExtractionSettings is MemorySourceExtractionConfig with every 0 = default key resolved.
type SourceExtractionSettings struct {
	Enabled      bool
	UnitsPerRun  int
	MaxTokens    int
	ChunkRunes   int
	MaxChunks    int
	RequestRunes int
	MaxAttempts  int
	// SourceNameRunes, MatchWordRunes and EchoMinWords: see MemorySourceExtractionConfig.
	SourceNameRunes int
	MatchWordRunes  int
	EchoMinWords    int
}

// Settings resolves the defaults, so they live in one place.
func (c MemorySourceExtractionConfig) Settings() SourceExtractionSettings {
	return SourceExtractionSettings{
		Enabled:         !c.Disabled,
		UnitsPerRun:     orDefault(c.UnitsPerRun, DefaultSourceExtractionUnitsPerRun),
		MaxTokens:       orDefault(c.MaxTokens, DefaultSourceExtractionMaxTokens),
		ChunkRunes:      orDefault(c.ChunkRunes, DefaultSourceExtractionChunkRunes),
		MaxChunks:       orDefault(c.MaxChunks, DefaultSourceExtractionMaxChunks),
		RequestRunes:    orDefault(c.RequestRunes, DefaultFactExtractionContextRunes),
		MaxAttempts:     orDefault(c.MaxAttempts, DefaultFactExtractionMaxAttempts),
		SourceNameRunes: orDefault(c.SourceNameRunes, DefaultSourceExtractionSourceNameRunes),
		MatchWordRunes:  orDefault(c.MatchWordRunes, DefaultSourceExtractionMatchWordRunes),
		EchoMinWords:    orDefault(c.EchoMinWords, DefaultSourceExtractionEchoMinWords),
	}
}

// MemoryReviewConfig sets the review queue of memory candidates made from outside-author text
// (memory.review).
//
// WHY. Only `roboticus memory review` resolved the queue, and items waited there for weeks. A pending
// item now expires, and the operator gets one notice for each new item (dreaming plan F6).
type MemoryReviewConfig struct {
	// ExpiryHours is how long a candidate waits for a decision before it expires.
	// 0 = DefaultMemoryReviewExpiryHours.
	ExpiryHours int `json:"expiry_hours" toml:"expiry_hours" mapstructure:"expiry_hours"`
}

// DefaultMemoryReviewExpiryHours is one week.
const DefaultMemoryReviewExpiryHours = 168

// Expiry returns how long a candidate waits before it expires.
func (c MemoryReviewConfig) Expiry() time.Duration {
	return time.Duration(orDefault(c.ExpiryHours, DefaultMemoryReviewExpiryHours)) * time.Hour
}

// MemoryInspirationConfig sets the idle reflection pass that proposes ideas from recent memory
// (memory.inspiration, dreaming plan phase 3). Every key is 0 = the default.
type MemoryInspirationConfig struct {
	// Episodes is how many of the newest episodes the pass reads.
	Episodes int `json:"episodes" toml:"episodes" mapstructure:"episodes"`
	// Facts is how many of the newest facts the pass reads.
	Facts int `json:"facts" toml:"facts" mapstructure:"facts"`
	// OpenLoops is how many of the newest open loops the pass reads.
	OpenLoops int `json:"open_loops" toml:"open_loops" mapstructure:"open_loops"`
	// IdeasPerRun is the most ideas one pass keeps. The prompt states the same number.
	IdeasPerRun int `json:"ideas_per_run" toml:"ideas_per_run" mapstructure:"ideas_per_run"`
	// MaxTokens caps the reply of the pass.
	MaxTokens int `json:"max_tokens" toml:"max_tokens" mapstructure:"max_tokens"`
	// SnippetRunes cuts each episode, fact or loop in the request.
	SnippetRunes int `json:"snippet_runes" toml:"snippet_runes" mapstructure:"snippet_runes"`
	// Candidates is how many pending ideas agency reads on one tick.
	Candidates int `json:"candidates" toml:"candidates" mapstructure:"candidates"`
	// PastProposals is how many of the newest accepted or rejected ideas the pass reads, so a rejected idea is not proposed again.
	PastProposals int `json:"past_proposals" toml:"past_proposals" mapstructure:"past_proposals"`
	// OpenLoopMaxAgeDays drops working_memory open loops older than this many days from reflection inputs.
	OpenLoopMaxAgeDays int `json:"open_loop_max_age_days" toml:"open_loop_max_age_days" mapstructure:"open_loop_max_age_days"`
	// EvidenceMaxAgeDays drops episodic and semantic memory older than this many days from reflection inputs.
	// 0 = auto (DefaultInspirationEvidenceMaxAgeDays); negative disables age filtering.
	EvidenceMaxAgeDays int `json:"evidence_max_age_days" toml:"evidence_max_age_days" mapstructure:"evidence_max_age_days"`
	// DedupLookbackHours bounds how many hours back newly proposed ideas are compared against existing
	// inspiration_ideas (any status) for duplicate evidence refs or topic overlap.
	// 0 = auto (DefaultInspirationDedupLookbackHours); negative disables lookback dedup.
	DedupLookbackHours int `json:"dedup_lookback_hours" toml:"dedup_lookback_hours" mapstructure:"dedup_lookback_hours"`
	// DedupSimilarityThreshold is the Jaccard token-overlap threshold [0, 1] on normalized title + next_step
	// above which a candidate idea is dropped as a rephrased duplicate of a recent idea.
	// 0 = auto (DefaultInspirationDedupSimilarityThreshold); negative disables token-overlap dedup.
	DedupSimilarityThreshold float64 `json:"dedup_similarity_threshold" toml:"dedup_similarity_threshold" mapstructure:"dedup_similarity_threshold"`
	// MaxPendingIdeas pauses new idle inspiration reflection passes once pending inspiration_ideas
	// reach or exceed this count (0 = auto DefaultInspirationMaxPendingIdeas; negative = unlimited).
	MaxPendingIdeas int `json:"max_pending_ideas" toml:"max_pending_ideas" mapstructure:"max_pending_ideas"`
}

// Defaults of memory.inspiration.
const (
	DefaultInspirationEpisodes                 = 12
	DefaultInspirationFacts                    = 20
	DefaultInspirationOpenLoops                = 10
	DefaultInspirationIdeasPerRun              = 3
	DefaultInspirationMaxTokens                = 700
	DefaultInspirationSnippetRunes             = 240
	DefaultInspirationCandidates               = 5
	DefaultInspirationPastProposals            = 10
	DefaultInspirationOpenLoopMaxAgeDays       = 3
	DefaultInspirationEvidenceMaxAgeDays       = 7
	DefaultInspirationDedupLookbackHours       = 72
	DefaultInspirationDedupSimilarityThreshold = 0.45
	DefaultInspirationMaxPendingIdeas          = 15
)

// InspirationSettings is MemoryInspirationConfig with every 0 = default key resolved.
type InspirationSettings struct {
	Episodes, Facts, OpenLoops, IdeasPerRun, MaxTokens, SnippetRunes, Candidates, PastProposals, OpenLoopMaxAgeDays int
	EvidenceMaxAgeDays                                                                                              int
	DedupLookbackHours                                                                                              int
	DedupSimilarityThreshold                                                                                        float64
	MaxPendingIdeas                                                                                                 int
}

// Settings resolves the defaults, so they live in one place.
func (c MemoryInspirationConfig) Settings() InspirationSettings {
	evidenceMaxAge := c.EvidenceMaxAgeDays
	if evidenceMaxAge == 0 {
		evidenceMaxAge = DefaultInspirationEvidenceMaxAgeDays
	} else if evidenceMaxAge < 0 {
		evidenceMaxAge = 0
	}
	dedupLookback := c.DedupLookbackHours
	if dedupLookback == 0 {
		dedupLookback = DefaultInspirationDedupLookbackHours
	} else if dedupLookback < 0 {
		dedupLookback = 0
	}
	dedupSim := c.DedupSimilarityThreshold
	if dedupSim == 0 {
		dedupSim = DefaultInspirationDedupSimilarityThreshold
	} else if dedupSim < 0 {
		dedupSim = 0
	}
	maxPending := c.MaxPendingIdeas
	if maxPending == 0 {
		maxPending = DefaultInspirationMaxPendingIdeas
	} else if maxPending < 0 {
		maxPending = 0
	}
	return InspirationSettings{
		Episodes:                 orDefault(c.Episodes, DefaultInspirationEpisodes),
		Facts:                    orDefault(c.Facts, DefaultInspirationFacts),
		OpenLoops:                orDefault(c.OpenLoops, DefaultInspirationOpenLoops),
		IdeasPerRun:              orDefault(c.IdeasPerRun, DefaultInspirationIdeasPerRun),
		MaxTokens:                orDefault(c.MaxTokens, DefaultInspirationMaxTokens),
		SnippetRunes:             orDefault(c.SnippetRunes, DefaultInspirationSnippetRunes),
		Candidates:               orDefault(c.Candidates, DefaultInspirationCandidates),
		PastProposals:            orDefault(c.PastProposals, DefaultInspirationPastProposals),
		OpenLoopMaxAgeDays:       orDefault(c.OpenLoopMaxAgeDays, DefaultInspirationOpenLoopMaxAgeDays),
		EvidenceMaxAgeDays:       evidenceMaxAge,
		DedupLookbackHours:       dedupLookback,
		DedupSimilarityThreshold: dedupSim,
		MaxPendingIdeas:          maxPending,
	}
}
