package configcmd

import (
	"os"
	"strings"
	"testing"

	"roboticus/internal/core"
)

// KOP-216: setup/init must source default model IDs from bundled_providers.toml
// rather than hardcoding model literals in Go.
func TestSetupAndInit_SourceDefaultModelsFromProviderData(t *testing.T) {
	for _, provider := range []string{"openai", "anthropic", "google", "moonshot", "openrouter", "deepseek", "venice", "ollama"} {
		if got := core.DefaultModelForProvider(provider); got == "" {
			t.Fatalf("bundled_providers.toml missing default_model for %q", provider)
		}
	}
	if got := core.DefaultPrimaryModel(); got == "" {
		t.Fatal("DefaultPrimaryModel() returned empty string")
	}

	for _, file := range []string{"init_cmd.go", "setup_config_toml.go"} {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		src := string(raw)
		for _, literal := range []string{"claude-sonnet-4-20250514", "gpt-4o", "deepseek-v4-flash", "kimi-k2.5", "gemini-3.1-pro-preview", "zai-org-glm-5.1", "llama3.2"} {
			if strings.Contains(src, literal) {
				t.Fatalf("%s must not hardcode model ID %q; source from core.DefaultModelForProvider", file, literal)
			}
		}
	}
}
