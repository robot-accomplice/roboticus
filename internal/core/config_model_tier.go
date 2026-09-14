package core

import (
	"fmt"
	"strings"
)

// validateModelPolicyTiers rejects a declared routing tier the router cannot parse.
//
// The value is REJECTED rather than coerced, for the same reason the authority strings are: silently
// treating "huge" as some default hands the operator a routing decision they did not make and cannot
// see. An empty tier is legal and means "infer it from the model name", which is the pre-existing
// behaviour (KOP-17 (#248)).
func (c *Config) validateModelPolicyTiers() error {
	for model, policy := range c.Models.Policy {
		if strings.TrimSpace(policy.Tier) == "" {
			continue
		}
		if !ValidModelTier(policy.Tier) {
			return fmt.Errorf("%w: models.policy.%s.tier must be one of %s; got %q",
				ErrConfig, model, strings.Join(ValidModelTierNames(), ", "), policy.Tier)
		}
	}
	return nil
}

// ValidModelTierNames are the accepted declared routing tiers. Defined here rather than imported from
// internal/llm because core must not depend on it; llm.ParseModelTier is the consumer side and the two
// are pinned together by a test.
func ValidModelTierNames() []string { return []string{"small", "medium", "large", "frontier"} }

// ValidModelTier reports whether name is an accepted declared routing tier.
func ValidModelTier(name string) bool {
	want := strings.ToLower(strings.TrimSpace(name))
	for _, v := range ValidModelTierNames() {
		if want == v {
			return true
		}
	}
	return false
}
