package core

import (
	"strings"
	"testing"
)

// A declared tier the router cannot parse is REJECTED, not coerced.
//
// Silently treating "huge" as some default hands the operator a routing decision they did not make
// and cannot see -- the same reasoning that makes the claim-authority strings reject rather than
// coerce. The error names the setting and the accepted values so the fix is obvious (KOP-17 (#248)).
func TestValidateModelPolicyTiers_RejectsAnUnknownTier(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Models.Policy = map[string]ModelPolicyConfig{
		"provider/some-model": {State: "enabled", Tier: "huge"},
	}
	err := cfg.validateModelPolicyTiers()
	if err == nil {
		t.Fatal("an unknown tier was accepted; the operator would get routing they never chose")
	}
	for _, want := range []string{"models.policy.provider/some-model.tier", "huge", "frontier"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error does not mention %q, so the operator cannot see what to fix: %v", want, err)
		}
	}
}

// Every accepted name validates, in any case, and an EMPTY tier is legal: it means "infer from the
// model name", which is the pre-existing behaviour. Without this the change would stop being additive
// and every existing config would newly fail to load.
func TestValidateModelPolicyTiers_AcceptsValidAndUndeclared(t *testing.T) {
	for _, tier := range []string{"small", "medium", "large", "frontier", "LARGE", " small ", ""} {
		cfg := DefaultConfig()
		cfg.Models.Policy = map[string]ModelPolicyConfig{"p/m": {State: "enabled", Tier: tier}}
		if err := cfg.validateModelPolicyTiers(); err != nil {
			t.Errorf("tier %q was rejected: %v", tier, err)
		}
	}
}

// The default config must validate. If a shipped default could not load, every fresh install would
// fail at boot.
func TestValidateModelPolicyTiers_DefaultConfigPasses(t *testing.T) {
	cfg := DefaultConfig()
	if err := cfg.validateModelPolicyTiers(); err != nil {
		t.Errorf("the shipped default config fails tier validation: %v", err)
	}
}
