package routes

import (
	"context"
	"encoding/json"
	"errors"
	"roboticus/internal/redact"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/keystore"
	"roboticus/internal/workspacestate"
)

// GetWorkspaceState returns live runtime state for the workspace page.
func GetWorkspaceState(store *db.Store, cfg *core.Config) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		resp, err := BuildWorkspaceStatePayload(r.Context(), store, cfg)
		if err != nil {
			log.Warn().Err(err).Msg("workspace state built with degraded registry")
		}
		writeJSON(w, http.StatusOK, resp)
	}
}

// BuildWorkspaceStatePayload builds the shared workspace topic/API payload.
// WebSocket topics call this directly; the HTTP route is a management/debug
// projection over the same producer, not the dashboard control path.
func BuildWorkspaceStatePayload(ctx context.Context, store *db.Store, cfg *core.Config) (map[string]any, error) {
	return workspacestate.BuildState(ctx, store, cfg, processStartTime)
}

// applyConfigPatch delegates to core.ApplyConfigPatch — the canonical config
// mutation path. Route handlers call this thin wrapper; they do not implement
// config persistence directly (architecture_rules.md §4.1, §4.2).
func applyConfigPatch(ctx context.Context, store *db.Store, configPath string, patch map[string]any, opts core.ConfigPatchOptions) (string, error) {
	return core.ApplyConfigPatchAtPathWithOptions(ctx, store, configPath, patch, opts)
}

// UpdateConfig applies a JSON config patch by loading the existing TOML config,
// merging the patch via JSON round-trip into the Config struct, validating the
// result, and writing valid TOML back to disk.
func UpdateConfig(cfg *core.Config, store *db.Store, configPaths ...string) http.HandlerFunc {
	configPath := ""
	if len(configPaths) > 0 {
		configPath = configPaths[0]
	}
	return func(w http.ResponseWriter, r *http.Request) {
		var patch map[string]any
		if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		if len(patch) == 0 {
			writeError(w, http.StatusBadRequest, "empty patch")
			return
		}

		path, err := applyConfigPatch(r.Context(), store, configPath, patch, core.ConfigPatchOptions{
			ConfirmUnsafe: unsafeConfigConfirmed(r),
		})
		if err != nil {
			if authorityErr, ok := core.IsAuthorityConfigChangeError(err); ok {
				writeJSON(w, http.StatusForbidden, authorityConfigRejectedPayload(authorityErr.Warnings))
				return
			}
			if unsafeErr, ok := core.IsUnsafeConfigChangeError(err); ok {
				writeJSON(w, http.StatusConflict, unsafeConfigConfirmationPayload(unsafeErr.Warnings))
				return
			}
			// Distinguish validation errors (client's fault) from internal errors.
			errMsg := err.Error()
			if _, ok := core.IsConfigValidationError(err); ok {
				writeError(w, http.StatusBadRequest, errMsg)
			} else {
				writeError(w, http.StatusInternalServerError, errMsg)
			}
			return
		}

		writeJSON(w, http.StatusOK, map[string]any{
			"status":           "patched",
			"keys":             len(patch),
			"path":             path,
			"restart_required": true,
		})
	}
}

func unsafeConfigConfirmed(r *http.Request) bool {
	if r == nil {
		return false
	}
	v := strings.TrimSpace(strings.ToLower(r.Header.Get("X-Roboticus-Confirm-Unsafe")))
	return v == "true" || v == "1" || v == "yes"
}

func unsafeConfigConfirmationPayload(warnings []string) map[string]any {
	return map[string]any{
		"status":                "confirmation_required",
		"confirmation_required": true,
		"warnings":              warnings,
		"detail":                "Unsafe configuration change requires explicit confirmation",
	}
}

func authorityConfigRejectedPayload(warnings []string) map[string]any {
	return map[string]any{
		"status":   "authority_change_rejected",
		"rejected": true,
		"warnings": warnings,
		"detail":   "Authority-bearing configuration (agency, security, approvals, wallet or the API key) cannot be changed through this API surface",
	}
}

// TestChannel sends a real round-trip test message through the named channel when a
// live sender is available (the running daemon), reporting whether it was delivered;
// it falls back to a config probe otherwise. The sender may be nil (e.g. tests or a
// non-daemon context), in which case it reports config status with an explanatory note.
func TestChannel(cfg *core.Config, sender workspacestate.ChannelTestSender) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		platform := chi.URLParam(r, "name")
		if platform == "" {
			writeError(w, http.StatusBadRequest, "platform name is required")
			return
		}

		result, err := workspacestate.TestChannelLive(r.Context(), cfg, sender, platform)
		if errors.Is(err, workspacestate.ErrUnknownChannel) {
			writeError(w, http.StatusNotFound, "unknown platform: "+platform)
			return
		}
		writeJSON(w, http.StatusOK, result)
	}
}

// SetProviderKey stores a provider API key in the encrypted keystore.
func SetProviderKey(ks *keystore.Keystore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		provider := chi.URLParam(r, "provider")
		var req struct {
			Key    string `json:"key"`
			APIKey string `json:"api_key"`
			ApiKey string `json:"apiKey"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		key := strings.TrimSpace(req.Key)
		if key == "" {
			key = strings.TrimSpace(req.APIKey)
		}
		if key == "" {
			key = strings.TrimSpace(req.ApiKey)
		}
		if key == "" {
			writeError(w, http.StatusBadRequest, "key is required")
			return
		}
		if ks == nil {
			writeError(w, http.StatusServiceUnavailable, "keystore not initialized")
			return
		}
		secretName := core.CanonicalProviderKeystoreName(provider)
		if err := ks.Set(secretName, key); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if err := ks.Save(); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to persist keystore: "+err.Error())
			return
		}
		// Re-arm redaction immediately: a key written here is resolvable and in use at once, so it
		// must be scrubbable at once -- not only after the next daemon restart.
		redact.RefreshFromKeystore(ks, redact.IdentityKeyPrefix, redact.CredentialKeyPrefix)
		writeJSON(w, http.StatusOK, map[string]string{"status": "saved", "provider": provider, "key_ref": secretName})
	}
}

// DeleteProviderKey removes a provider API key from the encrypted keystore.
func DeleteProviderKey(ks *keystore.Keystore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		provider := chi.URLParam(r, "provider")
		if ks == nil {
			writeError(w, http.StatusServiceUnavailable, "keystore not initialized")
			return
		}
		removed := false
		for _, name := range core.ProviderKeystoreNames(provider) {
			if err := ks.Delete(name); err == nil {
				removed = true
			}
		}
		if !removed {
			writeError(w, http.StatusNotFound, "provider key not found")
			return
		}
		if err := ks.Save(); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to persist keystore: "+err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "removed", "provider": provider})
	}
}
