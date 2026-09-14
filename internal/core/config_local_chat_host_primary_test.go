package core

import "testing"

// TestSyncBundledChatPrimary pins F10: a bundled-llama.cpp model swap repoints
// models.primary to the new gguf, but never hijacks a non-bundled primary.
func TestSyncBundledChatPrimary(t *testing.T) {
	cfg := &Config{}
	cfg.Models.Primary = "bundled-llama.cpp/old.gguf"
	syncBundledChatPrimary(cfg, "bundled-llama.cpp", "new.gguf")
	if cfg.Models.Primary != "bundled-llama.cpp/new.gguf" {
		t.Errorf("bundled primary not repointed: got %q", cfg.Models.Primary)
	}

	cfg.Models.Primary = "deepseek/deepseek-v4-pro"
	syncBundledChatPrimary(cfg, "bundled-llama.cpp", "new.gguf")
	if cfg.Models.Primary != "deepseek/deepseek-v4-pro" {
		t.Errorf("must not hijack a cloud primary: got %q", cfg.Models.Primary)
	}

	cfg.Models.Primary = "bundled-llama.cpp/old.gguf"
	syncBundledChatPrimary(cfg, "", "new.gguf")
	syncBundledChatPrimary(cfg, "bundled-llama.cpp", "")
	if cfg.Models.Primary != "bundled-llama.cpp/old.gguf" {
		t.Errorf("empty args must be a no-op: got %q", cfg.Models.Primary)
	}
}
