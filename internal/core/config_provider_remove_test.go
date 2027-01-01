package core_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/testutil"
)

// TestProviderRemove_StaysGoneAfterEffectiveReload reproduces the operator's recurring
// "ollama / ollama-gpu reappear after Remove" report at the persistence layer: the
// dashboard Remove drops the provider from `providers` and adds it to
// `disabled_bundled_providers`, then saves via ApplyConfigPatch. The bundled providers are
// re-merged on every effective load, so the removal only sticks if (a) the providers map
// replace persists and (b) the bundled re-merge honors the disabled list. This proves both.
func TestProviderRemove_StaysGoneAfterEffectiveReload(t *testing.T) {
	store := testutil.TempStore(t)
	testutil.SetHome(t, t.TempDir())
	if err := os.MkdirAll(filepath.Dir(core.ConfigFilePath()), 0o700); err != nil {
		t.Fatal(err)
	}
	// Start with ollama present as an explicit provider entry (as the effective config
	// shows it), plus another provider that must survive the removal.
	initial := "[providers.ollama]\nurl = \"http://127.0.0.1:11434\"\ntier = \"T1\"\nformat = \"openai\"\nis_local = true\n\n" +
		"[providers.keepme]\nurl = \"https://api.keep.example\"\ntier = \"T1\"\nformat = \"openai\"\n"
	if err := os.WriteFile(core.ConfigFilePath(), []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}

	// Simulate the dashboard Remove: providers map without ollama, ollama added to disabled.
	patch := map[string]any{
		"providers": map[string]any{
			"keepme": map[string]any{"url": "https://api.keep.example", "tier": "T1", "format": "openai"},
		},
		"disabled_bundled_providers": []any{"ollama"},
	}
	if _, err := core.ApplyConfigPatch(context.Background(), store, patch); err != nil {
		t.Fatalf("apply remove patch: %v", err)
	}

	// Effective reload: base load + the bundled provider re-merge the daemon/dashboard run.
	cfg, err := core.LoadConfigFromFile(core.ConfigFilePath())
	if err != nil {
		t.Fatal(err)
	}
	cfg.MergeBundledProviders()
	// The provider-pack file is optional in this test (no providers.toml is seeded), so the
	// merge is best-effort; the assertions below cover the disabled-list behavior regardless.
	_ = cfg.MergeProviderPackFromFile(filepath.Join(core.ConfigDir(), "providers.toml"))

	if _, present := cfg.Providers["ollama"]; present {
		t.Error("ollama reappeared after Remove — disabled_bundled_providers not honored on effective reload (persistence bug)")
	}
	if _, present := cfg.Providers["keepme"]; !present {
		t.Error("keepme was clobbered by the providers replace — Remove must not drop other providers")
	}
}
