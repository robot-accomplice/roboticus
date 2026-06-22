package configstate

import (
	"encoding/json"
	"path/filepath"

	"roboticus/internal/core"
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

func ReadKeystoreStatus(ks *core.Keystore) map[string]any {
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

// ProviderKeyStatus resolves the operator-facing key status through the same
// keystore lookup cascade used by runtime provider dispatch.
func ProviderKeyStatus(providerName string, provider core.ProviderConfig, ks *core.Keystore) (string, string) {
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
func ReadConfigView(cfg *core.Config, ks *core.Keystore) map[string]any {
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
