package core

import (
	"os"
	"path/filepath"
	"testing"
)

// KOP-187 (#435) shipped per-model temperature conformance in the bundled provider pack, and
// mergeProviderDefaults backfilled eleven provider fields without this one. Any install
// that already declared [providers.moonshot] therefore kept an empty behavior block and
// never saw fixed_temperature_models, so the conformance was inert on exactly the configs
// that exist in the field. Both ~/.roboticus and ~/.roboticus-dev carried the empty block.
//
// This is the third time a bundled Behavior field has been added without a backfill (the
// embedding fields at config_loader.go record the second), which is why the assertions
// below are about the merge contract rather than about Kimi.
func TestMergeBundledProviders_BackfillsFixedTemperatureOntoDeclaredProvider(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Providers = map[string]ProviderConfig{
		"moonshot": {
			URL:    "https://api.moonshot.ai",
			Format: "openai",
			// Behavior left zero-valued, which is what a struct-serialized config writes.
		},
	}

	cfg.MergeBundledProviders()

	got := cfg.Providers["moonshot"].Behavior.FixedTemperatureModels
	if len(got) == 0 {
		t.Fatal("declared moonshot provider was not backfilled with fixed_temperature_models, so per-model temperature conformance is inert")
	}
	if temp, ok := got["kimi-k3"]; !ok || temp != 1.0 {
		t.Fatalf("kimi-k3 fixed temperature not backfilled: got %v (present=%v), want 1", temp, ok)
	}
}

// The backfill must be per model, not per map. A user who pins one model must not lose the
// bundled entries for the others: that would leave the remaining models unconformed, which
// is the same inert outcome one level down.
func TestMergeBundledProviders_FixedTemperatureMergesPerModel(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Providers = map[string]ProviderConfig{
		"moonshot": {
			URL:    "https://api.moonshot.ai",
			Format: "openai",
			Behavior: ProviderBehavior{
				FixedTemperatureModels: map[string]float64{"kimi-k3": 0.7},
			},
		},
	}

	cfg.MergeBundledProviders()

	got := cfg.Providers["moonshot"].Behavior.FixedTemperatureModels
	if got["kimi-k3"] != 0.7 {
		t.Fatalf("explicit user temperature for kimi-k3 was overridden: got %v, want 0.7", got["kimi-k3"])
	}
	if temp, ok := got["kimi-k2.5"]; !ok || temp != 1.0 {
		t.Fatalf("bundled entry for an unpinned model was dropped: got %v (present=%v), want 1", temp, ok)
	}
}

// Reload parity, mirroring the reject_required_tool_choice case: the effective load is the
// path the daemon and the watcher use, and a backfill that only works in memory would still
// leave a running daemon unconformed.
func TestLoadEffectiveConfigFromFile_MergesFixedTemperatureModels(t *testing.T) {
	path := filepath.Join(t.TempDir(), "roboticus.toml")
	content := "agent.id = \"test-id\"\nagent.name = \"test-agent\"\n\n" +
		"[providers.moonshot]\nurl = \"https://api.moonshot.ai\"\nformat = \"openai\"\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadEffectiveConfigFromFile(path)
	if err != nil {
		t.Fatalf("LoadEffectiveConfigFromFile: %v", err)
	}
	if len(cfg.Providers["moonshot"].Behavior.FixedTemperatureModels) == 0 {
		t.Fatal("effective load must backfill fixed_temperature_models (reload parity with the boot path)")
	}
}
