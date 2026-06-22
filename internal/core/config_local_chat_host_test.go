package core_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"roboticus/internal/core"
	"roboticus/testutil"
)

// TestSetLocalChatHostModel_PreservesOtherModelsConfig is the load-bearing test:
// the shallow top-level merge in ApplyConfigPatch would clobber the whole [models]
// table if a partial patch were sent. This proves the canonical helper preserves
// primary + fallbacks while enabling and pinning the local chat host.
func TestSetLocalChatHostModel_PreservesOtherModelsConfig(t *testing.T) {
	store := testutil.TempStore(t)
	t.Setenv("HOME", t.TempDir())
	if err := os.MkdirAll(filepath.Dir(core.ConfigFilePath()), 0o700); err != nil {
		t.Fatal(err)
	}
	initial := "[models]\nprimary = \"my-primary\"\nfallbacks = [\"fb-1\", \"fb-2\"]\n"
	if err := os.WriteFile(core.ConfigFilePath(), []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}

	gguf := core.GGUFSpecConfig{Repo: "r/x", Revision: "rev", File: "m.gguf", SHA256: "abc", Size: 42}
	if _, err := core.SetLocalChatHostModel(context.Background(), store, gguf); err != nil {
		t.Fatalf("set local chat host model: %v", err)
	}

	cfg, err := core.LoadConfigFromFile(core.ConfigFilePath())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Models.Primary != "my-primary" {
		t.Errorf("primary was clobbered: %q", cfg.Models.Primary)
	}
	if len(cfg.Models.Fallback) != 2 || cfg.Models.Fallback[0] != "fb-1" {
		t.Errorf("fallbacks were clobbered: %v", cfg.Models.Fallback)
	}
	if !cfg.Models.LocalChatHost.Enable || cfg.Models.LocalChatHost.GGUF.Repo != "r/x" || cfg.Models.LocalChatHost.GGUF.SHA256 != "abc" {
		t.Errorf("local chat host not set correctly: %+v", cfg.Models.LocalChatHost)
	}
}
