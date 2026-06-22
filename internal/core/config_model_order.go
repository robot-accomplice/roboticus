package core

import (
	"context"
	"encoding/json"
	"fmt"
)

// SetModelOrder sets the primary model and ordered fallbacks, PRESERVING the rest of
// the models configuration (policy, routing, role_eligibility, local_chat_host, etc.).
// It is the canonical, shallow-merge-safe path for reordering the routing chain:
// ApplyConfigPatch overlays patch keys at the top level, so patching a partial
// {"models": {...}} would replace the whole [models] table and silently drop
// everything else. This loads the current config, overrides only primary + fallbacks,
// and patches back the complete models table.
//
// The change takes effect on the next daemon start — the router is built once at boot
// (model order is immutable at runtime). Returns the config path written.
func SetModelOrder(ctx context.Context, store DBExecer, primary string, fallbacks []string) (string, error) {
	if fallbacks == nil {
		fallbacks = []string{}
	}
	cfg, err := LoadConfigFromFile(ConfigFilePath())
	if err != nil {
		return "", fmt.Errorf("load config: %w", err)
	}
	cfg.Models.Primary = primary
	cfg.Models.Fallback = fallbacks

	raw, err := json.Marshal(cfg.Models)
	if err != nil {
		return "", fmt.Errorf("marshal models config: %w", err)
	}
	var modelsMap map[string]any
	if err := json.Unmarshal(raw, &modelsMap); err != nil {
		return "", fmt.Errorf("encode models patch: %w", err)
	}
	return ApplyConfigPatch(ctx, store, map[string]any{"models": modelsMap})
}
