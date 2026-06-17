// Code organization: test file split by responsibility (~500-line cap).

package core

import (
	"os"
	"path/filepath"
	"testing"
)

// ---------------------------------------------------------------------------
// config.go — MergeBundledProviders, parseBundledProviders
// ---------------------------------------------------------------------------

func TestMergeBundledProviders(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Providers = make(map[string]ProviderConfig)

	cfg.MergeBundledProviders()

	// Should have multiple bundled providers.
	if len(cfg.Providers) == 0 {
		t.Fatal("should have bundled providers after merge")
	}

	// Check specific known providers from bundled_providers.toml.
	for _, name := range []string{"ollama", "openai", "anthropic", "google", "deepseek", "venice"} {
		if _, ok := cfg.Providers[name]; !ok {
			t.Errorf("missing bundled provider %q", name)
		}
	}

	// Ollama should be local.
	if !cfg.Providers["ollama"].IsLocal {
		t.Error("ollama should be is_local=true")
	}

	// Anthropic should have extra_headers.
	if cfg.Providers["anthropic"].ExtraHeaders == nil {
		t.Error("anthropic should have extra_headers")
	}
	if cfg.Providers["anthropic"].ExtraHeaders["anthropic-version"] != "2023-06-01" {
		t.Error("anthropic should have anthropic-version header")
	}

	deepseek := cfg.Providers["deepseek"]
	if deepseek.URL != "https://api.deepseek.com" {
		t.Errorf("deepseek URL = %q", deepseek.URL)
	}
	if deepseek.Format != "openai" {
		t.Errorf("deepseek format = %q, want openai", deepseek.Format)
	}
	if deepseek.ChatPath != "/chat/completions" {
		t.Errorf("deepseek chat path = %q, want /chat/completions", deepseek.ChatPath)
	}
	if !deepseek.Behavior.RequiresReasoningContentForToolCalls() {
		t.Error("deepseek should require reasoning_content for assistant tool-call replay")
	}
	if !deepseek.Behavior.RejectsImageContent() {
		t.Error("deepseek should reject direct image content dispatch")
	}
	if !deepseek.Behavior.RejectsRequiredToolChoice() {
		t.Error("deepseek should reject required tool-choice dispatch")
	}

	venice := cfg.Providers["venice"]
	if venice.URL != "https://api.venice.ai/api/v1" {
		t.Errorf("venice URL = %q", venice.URL)
	}
	if venice.Format != "openai" {
		t.Errorf("venice format = %q, want openai", venice.Format)
	}
	if venice.ChatPath != "/chat/completions" {
		t.Errorf("venice chat path = %q, want /chat/completions", venice.ChatPath)
	}
	if venice.APIKeyRef != "venice_api_key" {
		t.Errorf("venice api_key_ref = %q, want venice_api_key", venice.APIKeyRef)
	}
}

func TestMergeBundledProviders_UserOverride(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Providers = map[string]ProviderConfig{
		"ollama": {URL: "http://custom:1234", Tier: "T0"},
	}

	cfg.MergeBundledProviders()

	// User's ollama should take precedence.
	if cfg.Providers["ollama"].URL != "http://custom:1234" {
		t.Error("user-defined provider should take precedence over bundled")
	}
	if cfg.Providers["ollama"].Tier != "T0" {
		t.Error("user-defined tier should be preserved")
	}

	// Other bundled providers should still be added.
	if _, ok := cfg.Providers["openai"]; !ok {
		t.Error("non-overridden bundled providers should be added")
	}
}

func TestMergeBundledProviders_FillsMissingBehaviorButPreservesExplicitOverride(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Providers = map[string]ProviderConfig{
		"deepseek": {URL: "https://operator.deepseek.test"},
	}

	cfg.MergeBundledProviders()

	if !cfg.Providers["deepseek"].Behavior.RequiresReasoningContentForToolCalls() {
		t.Fatal("bundled behavior should fill missing operator provider behavior")
	}
	if !cfg.Providers["deepseek"].Behavior.RejectsImageContent() {
		t.Fatal("bundled behavior should fill missing image-content capability behavior")
	}
	if !cfg.Providers["deepseek"].Behavior.RejectsRequiredToolChoice() {
		t.Fatal("bundled behavior should fill missing required-tool-choice behavior")
	}

	disabled := false
	cfg = DefaultConfig()
	cfg.Providers = map[string]ProviderConfig{
		"deepseek": {
			URL: "https://operator.deepseek.test",
			Behavior: ProviderBehavior{
				RequireReasoningContentForToolCalls: &disabled,
				RejectImageContent:                  &disabled,
				RejectRequiredToolChoice:            &disabled,
			},
		},
	}

	cfg.MergeBundledProviders()

	if cfg.Providers["deepseek"].Behavior.RequiresReasoningContentForToolCalls() {
		t.Fatal("explicit operator provider behavior override should be preserved")
	}
	if cfg.Providers["deepseek"].Behavior.RejectsImageContent() {
		t.Fatal("explicit operator image-content behavior override should be preserved")
	}
	if cfg.Providers["deepseek"].Behavior.RejectsRequiredToolChoice() {
		t.Fatal("explicit operator required-tool-choice behavior override should be preserved")
	}
}

func TestMergeProviderPackFromFile_PrecedesBundledDefaults(t *testing.T) {
	dir := t.TempDir()
	pack := filepath.Join(dir, "providers.toml")
	if err := os.WriteFile(pack, []byte(`
[providers.deepseek]
url = "https://pack.deepseek.test"
tier = "T3"
format = "openai"
chat_path = "/chat/completions"
api_key_ref = "deepseek_api_key"

[providers.example]
url = "https://example.test"
tier = "T3"
format = "openai"
chat_path = "/v1/chat/completions"
`), 0o600); err != nil {
		t.Fatalf("write provider pack: %v", err)
	}

	cfg := DefaultConfig()
	cfg.Providers = map[string]ProviderConfig{
		"deepseek": {URL: "https://operator.deepseek.test"},
	}

	if err := cfg.MergeProviderPackFromFile(pack); err != nil {
		t.Fatalf("MergeProviderPackFromFile: %v", err)
	}
	cfg.MergeBundledProviders()

	if cfg.Providers["deepseek"].URL != "https://operator.deepseek.test" {
		t.Fatal("operator provider URL should win over provider pack and bundled defaults")
	}
	if cfg.Providers["deepseek"].ChatPath != "/chat/completions" {
		t.Fatal("provider pack should fill missing operator provider fields")
	}
	if !cfg.Providers["deepseek"].Behavior.RequiresReasoningContentForToolCalls() {
		t.Fatal("bundled behavior should fill missing provider-pack behavior fields")
	}
	if !cfg.Providers["deepseek"].Behavior.RejectsRequiredToolChoice() {
		t.Fatal("bundled behavior should fill missing provider-pack required-tool-choice fields")
	}
	if cfg.Providers["example"].URL != "https://example.test" {
		t.Fatal("provider pack should add providers absent from operator config")
	}
	if _, ok := cfg.Providers["openai"]; !ok {
		t.Fatal("bundled providers should remain final fallback")
	}
}

func TestMergeBundledProviders_NilProviders(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Providers = nil

	cfg.MergeBundledProviders()

	if cfg.Providers == nil {
		t.Error("providers should be initialized")
	}
	if len(cfg.Providers) == 0 {
		t.Error("should have bundled providers")
	}
}
