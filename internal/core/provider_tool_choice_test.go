package core

import (
	"os"
	"path/filepath"
	"testing"
)

// Local OpenAI-compatible inference servers expose an OpenAI-shaped endpoint but
// do NOT reliably honor tool_choice=required. The bundled defaults must declare
// reject_required_tool_choice so the LLM service downgrades required->auto on the
// wire and lets the truthfulness guards (not a hard fail) judge the answer.
//
// Regression guard: when required-tool-choice enforcement keyed its Ollama
// handling on provider.Format==FormatOllama, real local servers configured
// format='openai' bypassed it — tool_choice=required reached Ollama, Ollama
// ignored it, and the service mistook that for a provider that honors required
// but ignored it, hard-failing every local tool turn into a degradation message.
func TestBundledProviders_LocalServersRejectRequiredToolChoice(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Providers = nil // start clean; rely on bundled defaults
	cfg.MergeBundledProviders()

	for _, name := range []string{"ollama", "sglang", "vllm", "docker-model-runner", "llama-cpp", "strata"} {
		p, ok := cfg.Providers[name]
		if !ok {
			t.Fatalf("bundled provider %q missing", name)
		}
		if !p.Behavior.RejectsRequiredToolChoice() {
			t.Errorf("local provider %q must set reject_required_tool_choice=true "+
				"(OpenAI-compat endpoint does not honor tool_choice=required)", name)
		}
	}
}

// The dev/production case: a user config that explicitly declares the ollama
// provider with an EMPTY behavior block (RejectRequiredToolChoice nil — the shape
// struct-serialized settings write) must be backfilled to true from the bundled
// default. This is the exact config that produced the live hard-fail regression.
func TestMergeBundledProviders_BackfillsRejectRequiredOntoEmptyBehavior(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Providers = map[string]ProviderConfig{
		"ollama": {
			URL:     "http://127.0.0.1:11434",
			Format:  "openai",
			IsLocal: true,
			// Behavior left zero-valued: RejectRequiredToolChoice == nil.
		},
	}

	cfg.MergeBundledProviders()

	if !cfg.Providers["ollama"].Behavior.RejectsRequiredToolChoice() {
		t.Fatal("empty ollama behavior was not backfilled to reject_required_tool_choice=true")
	}
}

// Hot-reload parity: the ConfigWatcher reload path must load through
// LoadEffectiveConfigFromFile so bundled provider behaviors survive a reload.
// A reload through plain LoadConfigFromFile would return ollama with a nil
// behavior block, silently stripping reject_required_tool_choice from the
// running daemon and re-introducing the local tool-turn hard-fail.
func TestLoadEffectiveConfigFromFile_MergesBundledProviderBehavior(t *testing.T) {
	path := filepath.Join(t.TempDir(), "roboticus.toml")
	content := "agent.id = \"test-id\"\nagent.name = \"test-agent\"\n\n" +
		"[providers.ollama]\nurl = \"http://127.0.0.1:11434\"\nformat = \"openai\"\nis_local = true\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadEffectiveConfigFromFile(path)
	if err != nil {
		t.Fatalf("LoadEffectiveConfigFromFile: %v", err)
	}
	if !cfg.Providers["ollama"].Behavior.RejectsRequiredToolChoice() {
		t.Fatal("effective load must backfill reject_required_tool_choice onto ollama (reload parity with the boot path)")
	}
}

// An explicit user value must still win over the bundled default (backfill only
// fills nil, never overrides).
func TestMergeBundledProviders_DoesNotOverrideExplicitRejectRequired(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Providers = map[string]ProviderConfig{
		"vllm": {
			URL:     "http://127.0.0.1:8000",
			Format:  "openai",
			IsLocal: true,
			Behavior: ProviderBehavior{
				// User runs a vLLM build that DOES honor required; opt back in.
				RejectRequiredToolChoice: func() *bool { b := false; return &b }(),
			},
		},
	}

	cfg.MergeBundledProviders()

	if cfg.Providers["vllm"].Behavior.RejectsRequiredToolChoice() {
		t.Fatal("explicit reject_required_tool_choice=false was overridden by bundled default")
	}
}
