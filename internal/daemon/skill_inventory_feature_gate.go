package daemon

import (
	"context"
	"sort"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agent/skills"
)

// SkillFeatureGate reports which required settings of an app feature are unset.
// configstate.FeatureGate satisfies it.
type SkillFeatureGate interface {
	FeatureReady(ctx context.Context, feature string) (missing []string, err error)
}

// SetFeatureGate installs the gate that decides whether skills declaring requires_feature load.
func (i *skillInventory) SetFeatureGate(g SkillFeatureGate) {
	if i != nil {
		i.gate = g
	}
}

// BlockedFeatures returns, per skill name, the missing setting keys that keep it from loading
// as of the last Reload.
func (i *skillInventory) BlockedFeatures() map[string][]string {
	if i == nil {
		return nil
	}
	i.mu.RLock()
	defer i.mu.RUnlock()
	out := make(map[string][]string, len(i.blocked))
	for name, keys := range i.blocked {
		out[name] = append([]string(nil), keys...)
	}
	return out
}

// featureBlock reports whether the skill must stay unloaded, and the missing keys. A skill with no
// requires_feature is never gated. A gated skill fails closed: no gate or a gate error blocks it.
func (i *skillInventory) featureBlock(ctx context.Context, skill *skills.Skill) ([]string, bool) {
	feature := strings.TrimSpace(skill.Manifest.RequiresFeature)
	if feature == "" {
		return nil, false
	}
	if i.gate == nil {
		log.Warn().Str("skill", skill.Name()).Str("feature", feature).
			Msg("skill blocked: it requires a feature but no feature gate is configured")
		return nil, true
	}
	missing, err := i.gate.FeatureReady(ctx, feature)
	if err != nil {
		log.Warn().Err(err).Str("skill", skill.Name()).Str("feature", feature).
			Msg("skill blocked: could not check required settings")
		return nil, true
	}
	if len(missing) == 0 {
		return nil, false
	}
	sort.Strings(missing)
	log.Warn().Str("skill", skill.Name()).Str("feature", feature).
		Strs("missing_settings", missing).
		Msg("skill not loaded: required settings are unset (run `roboticus setup`)")
	return missing, true
}
