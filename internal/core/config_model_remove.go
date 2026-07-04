package core

import (
	"context"
	"fmt"
	"strings"
)

// RemoveModelFromRouting removes a model from the configured routing chain
// (primary and fallbacks) and clears per-model settings (policy, role
// eligibility, overrides, timeouts). If the removed model is the current
// primary, the first fallback is promoted. At least one model must remain in
// the chain. Routing references (blocked_models, canary_model) that match the
// model are also cleared.
//
// It is the canonical path for dropping a routed model: it loads the current
// config, applies the removal to the in-memory [models] table, and writes the
// complete config back via writeModelsConfig (a full TOML rewrite). The full
// rewrite is required because map-key deletions (policy, overrides, etc.) only
// persist when the whole table is replaced; a JSON merge would resurrect the
// deleted keys.
//
// The change takes effect on the next daemon start. Returns the config path
// written.
func RemoveModelFromRouting(ctx context.Context, store DBExecer, model string) (string, error) {
	model = strings.TrimSpace(model)
	if model == "" {
		return "", fmt.Errorf("%w: model is required", ErrConfig)
	}

	var outPath string
	werr := RunSerializedConfigWrite(ctx, func() error {
		cfg, err := LoadConfigFromFile(ConfigFilePath())
		if err != nil {
			return fmt.Errorf("load config: %w", err)
		}

		found := false
		// Purge EVERY fallback occurrence first (not `else if` gated on primary) so a model
		// that is both the primary AND a fallback entry is fully removed, never left routing.
		if filtered, removed := removeConfigString(cfg.Models.Fallback, model); removed {
			cfg.Models.Fallback = filtered
			found = true
		}
		// If it was (also) the primary, promote the first SURVIVING fallback.
		if cfg.Models.Primary == model {
			found = true
			if len(cfg.Models.Fallback) == 0 {
				return fmt.Errorf("%w: cannot remove primary model %q: no fallbacks to promote (configure another model first)", ErrConfig, model)
			}
			cfg.Models.Primary = cfg.Models.Fallback[0]
			cfg.Models.Fallback = append([]string(nil), cfg.Models.Fallback[1:]...)
		}

		if _, ok := cfg.Models.Policy[model]; ok {
			delete(cfg.Models.Policy, model)
			found = true
		}
		if _, ok := cfg.Models.RoleEligibility[model]; ok {
			delete(cfg.Models.RoleEligibility, model)
			found = true
		}
		if _, ok := cfg.Models.ModelOverrides[model]; ok {
			delete(cfg.Models.ModelOverrides, model)
			found = true
		}
		if cfg.Models.Timeouts != nil {
			if _, ok := cfg.Models.Timeouts[model]; ok {
				delete(cfg.Models.Timeouts, model)
				found = true
			}
		}
		if filtered, removed := removeConfigString(cfg.Models.Routing.BlockedModels, model); removed {
			cfg.Models.Routing.BlockedModels = filtered
			found = true
		}
		if cfg.Models.Routing.CanaryModel == model {
			cfg.Models.Routing.CanaryModel = ""
			cfg.Models.Routing.CanaryFraction = 0
			found = true
		}

		if !found {
			return fmt.Errorf("%w: model %q not found in configuration", ErrNotFound, model)
		}

		p, err := writeModelsConfig(ctx, store, cfg)
		outPath = p
		return err
	})
	return outPath, werr
}

func removeConfigString(values []string, target string) ([]string, bool) {
	if len(values) == 0 {
		return values, false
	}
	out := make([]string, 0, len(values))
	found := false
	for _, value := range values {
		if value == target {
			found = true
			continue
		}
		out = append(out, value)
	}
	return out, found
}
