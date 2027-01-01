package configstate

import (
	"encoding/json"
	"errors"
	"path/filepath"

	"roboticus/internal/core"
	"roboticus/internal/keystore"
)

func ReadCapabilities() map[string]any {
	return map[string]any{
		"capabilities": []string{
			"chat", "tool-use", "multi-model", "memory",
			"multi-channel", "scheduling", "multi-agent",
		},
		// server/a2a stay read-only from the dashboard (changing the bind/port
		// that serves this dashboard is a foot-gun). wallet is intentionally NOT
		// here: its fields persist via config.patch and are flagged restart-required
		// by the schema, so the dashboard can edit chain/RPC/USDC settings.
		"immutable_sections": []string{"server", "a2a"},
	}
}

func ReadKeystoreStatus(ks *keystore.Keystore) map[string]any {
	unlocked := ks != nil && ks.IsUnlocked()
	resp := map[string]any{
		"unlocked": unlocked,
		"path":     filepath.Join(core.ConfigDir(), "keystore.enc"),
	}
	if unlocked {
		resp["stored_keys"] = ks.Count()
		resp["keys"] = ks.List()
	}
	return resp
}

// ErrKeystoreLocked means an unlock request found the keystore locked. The keystore is opened once
// at boot, and a failed open (wrong ROBOTICUS_MASTER_KEY, unreadable machine-id) cannot be repaired in
// place, so the request fails instead of claiming success.
var ErrKeystoreLocked = errors.New("keystore is locked: it failed to open at startup; unlock the login Keychain or set ROBOTICUS_MASTER_KEY, then restart the daemon")

// KeystoreUnlockResult answers an unlock request with the REAL lock state, for both the REST and
// websocket adapters. Rust's keystore_unlock checks is_unlocked() first and returns an error when
// the keystore stays locked; answering "already_unlocked" for a locked keystore hides the failure.
func KeystoreUnlockResult(ks *keystore.Keystore) (map[string]any, error) {
	if ks == nil || !ks.IsUnlocked() {
		return nil, ErrKeystoreLocked
	}
	return map[string]any{"unlocked": true, "action": "already_unlocked"}, nil
}

// ProviderKeyStatus resolves the operator-facing key status through the same
// keystore lookup cascade used by runtime provider dispatch.
func ProviderKeyStatus(providerName string, provider core.ProviderConfig, ks *keystore.Keystore) (string, string) {
	if provider.IsLocal {
		return "not_required", "local"
	}
	if ks != nil && ks.IsUnlocked() {
		for _, name := range core.ProviderKeyLookupNames(providerName, provider.APIKeyRef) {
			if val := ks.GetOrEmpty(name); val != "" {
				if name == provider.APIKeyRef {
					return "configured", "keystore_ref"
				}
				if name == core.CanonicalProviderKeystoreName(provider.APIKeyRef) && provider.APIKeyRef != "" {
					return "configured", "keystore_ref"
				}
				return "configured", "keystore"
			}
		}
	}
	return "missing", "none"
}

// ReadConfigView returns the runtime config as a map enriched with UI-facing
// metadata that must be identical across REST and websocket adapters.
func ReadConfigView(cfg *core.Config, ks *keystore.Keystore) map[string]any {
	if cfg == nil {
		return map[string]any{}
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		return map[string]any{}
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		return map[string]any{}
	}
	providers, ok := out["providers"].(map[string]any)
	if !ok {
		return out
	}
	for name, pRaw := range providers {
		pMap, ok := pRaw.(map[string]any)
		if !ok {
			continue
		}
		provCfg := cfg.Providers[name]
		status, source := ProviderKeyStatus(name, provCfg, ks)
		pMap["_key_status"] = status
		pMap["_key_source"] = source
		pMap["is_local"] = provCfg.IsLocal
	}
	return out
}
