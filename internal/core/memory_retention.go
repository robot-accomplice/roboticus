package core

import (
	"fmt"
	"strings"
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
	bad := func(format string, args ...any) error {
		return fmt.Errorf("%w: memory.retention: %s", ErrConfig, fmt.Sprintf(format, args...))
	}
	if r.ColdDays < 0 || r.StaleDays < 0 {
		return bad("cold_days and stale_days must not be negative (0 disables the rule)")
	}
	if !(r.DecayFactor > 0 && r.DecayFactor <= 1) {
		return bad("decay_factor must be in (0,1], got %v", r.DecayFactor)
	}
	if r.DecayFloor < 0 || r.DecayFloor > 1 {
		return bad("decay_floor must be in [0,1], got %v", r.DecayFloor)
	}
	seen := map[string]bool{}
	for i, o := range r.Overrides {
		where := fmt.Sprintf("override[%d]", i)
		if o.Tier != MemoryTierSemantic.String() && o.Tier != MemoryTierEpisodic.String() {
			return bad("%s: unknown tier %q (want %q or %q)", where, o.Tier, MemoryTierSemantic, MemoryTierEpisodic)
		}
		if strings.TrimSpace(o.Category) == "" {
			return bad("%s: category must not be empty", where)
		}
		key := o.Tier + "/" + o.Category
		if seen[key] {
			return bad("%s: duplicate override for %s", where, key)
		}
		seen[key] = true
		if o.ColdDays != nil && *o.ColdDays < 0 {
			return bad("%s: cold_days must not be negative (0 disables the rule)", where)
		}
		if o.StaleDays != nil && *o.StaleDays < 0 {
			return bad("%s: stale_days must not be negative (0 disables the rule)", where)
		}
		if o.Tier == MemoryTierEpisodic.String() && (o.DecayFactor != nil || o.DecayFloor != nil) {
			return bad("%s: decay_factor and decay_floor apply to the semantic tier only, not episodic", where)
		}
		if o.DecayFactor != nil && !(*o.DecayFactor > 0 && *o.DecayFactor <= 1) {
			return bad("%s: decay_factor must be in (0,1], got %v", where, *o.DecayFactor)
		}
		if o.DecayFloor != nil && (*o.DecayFloor < 0 || *o.DecayFloor > 1) {
			return bad("%s: decay_floor must be in [0,1], got %v", where, *o.DecayFloor)
		}
	}
	return nil
}
