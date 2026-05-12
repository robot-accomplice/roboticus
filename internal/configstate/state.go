package configstate

import (
	"path/filepath"

	"roboticus/internal/core"
)

func ReadCapabilities() map[string]any {
	return map[string]any{
		"capabilities": []string{
			"chat", "tool-use", "multi-model", "memory",
			"multi-channel", "scheduling", "multi-agent",
		},
		"immutable_sections": []string{"server", "a2a", "wallet"},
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
