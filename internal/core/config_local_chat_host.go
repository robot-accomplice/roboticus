package core

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/rs/zerolog/log"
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
//
// One config field IS intentionally updated besides local_chat_host: models.primary,
// but only when it already targets the bundled chat host (F10). Otherwise a live
// model swap pinned a new gguf into local_chat_host but left models.primary on the
// OLD gguf, and status/health/routing identity (which read models.primary) reported
// the stale model. chatProviderName is the bundled chat provider name, passed by
// callers (which import llm) so core needn't import llm.
func SetLocalChatHostModel(ctx context.Context, store DBExecer, gguf GGUFSpecConfig, chatProviderName string) (string, error) {
	var path string
	err := RunSerializedConfigWrite(ctx, func() error {
		cfg, e := LoadConfigFromFile(ConfigFilePath())
		if e != nil {
			return fmt.Errorf("load config: %w", e)
		}
		cfg.Models.LocalChatHost = LocalChatHostConfig{Enable: true, GGUF: gguf}
		syncBundledChatPrimary(&cfg, chatProviderName, gguf.File)
		p, e := writeModelsConfig(ctx, store, cfg)
		path = p
		return e
	})
	return path, err
}

// syncBundledChatPrimary repoints models.primary to the newly pinned bundled-chat
// gguf, but ONLY when primary already targets the bundled chat host — so it never
// hijacks a cloud or other configured primary. No-op when the provider name or gguf
// file is empty.
func syncBundledChatPrimary(cfg *Config, chatProviderName, ggufFile string) {
	if chatProviderName == "" || ggufFile == "" {
		return
	}
	prefix := chatProviderName + "/"
	if strings.HasPrefix(cfg.Models.Primary, prefix) {
		cfg.Models.Primary = prefix + ggufFile
	}
}

// DisableLocalChatHost turns the bundled local chat host OFF, preserving all other
// models configuration (and the pinned GGUF, so re-enabling restores the same
// model). Mirror of SetLocalChatHostModel for the Models-page disable control; the
// change takes effect on the next daemon start.
func DisableLocalChatHost(ctx context.Context, store DBExecer) (string, error) {
	var path string
	err := RunSerializedConfigWrite(ctx, func() error {
		cfg, e := LoadConfigFromFile(ConfigFilePath())
		if e != nil {
			return fmt.Errorf("load config: %w", e)
		}
		cfg.Models.LocalChatHost.Enable = false
		p, e := writeModelsConfig(ctx, store, cfg)
		path = p
		return e
	})
	return path, err
}

// writeModelsConfig replaces the complete [models] table on disk. Callers load
// config, mutate cfg.Models, and pass the resulting Config so map-key deletions
// (policy, overrides, etc.) persist — an ApplyConfigPatch JSON-merge would
// resurrect keys absent from the patch. Shared by model-order, local-chat-host,
// and remove. Returns the config path written.
func writeModelsConfig(ctx context.Context, store DBExecer, cfg Config) (string, error) {
	path := selectedConfigPath(ConfigFilePath())
	merged, err := LoadConfigFromFile(path)
	if err != nil {
		return "", fmt.Errorf("load config: %w", err)
	}
	priorModels := merged.Models
	merged.Models = cfg.Models

	if err := merged.Validate(); err != nil {
		msg := fmt.Sprintf("validation failed: %v", err)
		return path, &ConfigValidationError{Message: msg, Err: err}
	}

	if store != nil {
		// Record the before/after routing state so an RCA can see exactly what the
		// models table became (which model was removed/promoted is visible from the
		// primary/fallback delta) rather than just that "models" was replaced.
		auditJSON, _ := json.Marshal(map[string]any{
			"section":              "models",
			"operation":            "replace",
			"prior_primary":        priorModels.Primary,
			"prior_fallback":       priorModels.Fallback,
			"new_primary":          merged.Models.Primary,
			"new_fallback":         merged.Models.Fallback,
			"local_chat_host":      merged.Models.LocalChatHost.Enable,
			"policy_model_count":   len(merged.Models.Policy),
			"override_model_count": len(merged.Models.ModelOverrides),
		})
		if _, err := store.ExecContext(ctx,
			`INSERT INTO identity (key, value) VALUES ('config_patch:latest', ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
			string(auditJSON)); err != nil {
			log.Warn().Err(err).Msg("config_service: audit trail persist failed")
		}
	}

	tomlBytes, err := MarshalTOML(&merged)
	if err != nil {
		return path, fmt.Errorf("marshal config TOML: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return path, fmt.Errorf("create config dir: %w", err)
	}
	if err := atomicWriteFile(path, tomlBytes, ConfigFilePerm); err != nil {
		return path, fmt.Errorf("write config file: %w", err)
	}
	return path, nil
}
