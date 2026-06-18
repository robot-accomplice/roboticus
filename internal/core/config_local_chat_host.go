package core

import (
	"context"
	"encoding/json"
	"fmt"
)

// SetLocalChatHostModel enables the bundled local chat host and pins it to the
// given model, PRESERVING all other models configuration (primary, fallbacks,
// routing, etc.). It is the canonical, shallow-merge-safe path for switching the
// local chat model: ApplyConfigPatch overlays patch keys at the top level, so
// patching a partial {"models": {...}} would replace the whole [models] table and
// silently drop everything else. This loads the current config, overrides only the
// local_chat_host section, and patches back the complete models table.
//
// It is shared by setup, any CLI surface, and the agent advisor tool so none of
// them re-implement (and risk diverging on) the merge. Returns the config path
// written. The change takes effect on the next daemon start (the router and chat
// host are built once at boot).
func SetLocalChatHostModel(ctx context.Context, store DBExecer, gguf GGUFSpecConfig) (string, error) {
	cfg, err := LoadConfigFromFile(ConfigFilePath())
	if err != nil {
		return "", fmt.Errorf("load config: %w", err)
	}
	cfg.Models.LocalChatHost = LocalChatHostConfig{Enable: true, GGUF: gguf}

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
