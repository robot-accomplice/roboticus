package core_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/testutil"
)

// TestSetLocalChatHostModel_PreservesOtherModelsConfig is the load-bearing test:
// the shallow top-level merge in ApplyConfigPatch would clobber the whole [models]
// table if a partial patch were sent. This proves the canonical helper preserves
// primary + fallbacks while enabling and pinning the local chat host.
func TestSetLocalChatHostModel_PreservesOtherModelsConfig(t *testing.T) {
	store := testutil.TempStore(t)
	testutil.SetHome(t, t.TempDir())
	if err := os.MkdirAll(filepath.Dir(core.ConfigFilePath()), 0o700); err != nil {
		t.Fatal(err)
	}
	initial := "[models]\nprimary = \"my-primary\"\nfallbacks = [\"fb-1\", \"fb-2\"]\n"
	if err := os.WriteFile(core.ConfigFilePath(), []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}

	gguf := core.GGUFSpecConfig{Repo: "r/x", Revision: "rev", File: "m.gguf", SHA256: "abc", Size: 42}
	if _, err := core.SetLocalChatHostModel(context.Background(), store, gguf, "bundled-llama.cpp"); err != nil {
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

// TestDisableLocalChatHost_PersistsDisabled guards a subtle theater bug: config writes go
// through ApplyConfigPatch (a deep JSON merge), so an omitted key keeps the prior value.
// When Enable was `json:"enable,omitempty"`, disabling marshaled Enable=false to nothing,
// the merge left enable=true, and the sidecar kept serving (disable silently no-opped).
// This proves disable actually persists enable=false through the enable->disable round-trip.
func TestDisableLocalChatHost_PersistsDisabled(t *testing.T) {
	store := testutil.TempStore(t)
	testutil.SetHome(t, t.TempDir())
	if err := os.MkdirAll(filepath.Dir(core.ConfigFilePath()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(core.ConfigFilePath(), []byte("[models]\nprimary = \"p\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	gguf := core.GGUFSpecConfig{Repo: "r/x", Revision: "rev", File: "m.gguf", SHA256: "abc", Size: 42}
	if _, err := core.SetLocalChatHostModel(context.Background(), store, gguf, "bundled-llama.cpp"); err != nil {
		t.Fatalf("enable: %v", err)
	}
	if cfg, _ := core.LoadConfigFromFile(core.ConfigFilePath()); !cfg.Models.LocalChatHost.Enable {
		t.Fatal("precondition: host should be enabled after SetLocalChatHostModel")
	}

	if _, err := core.DisableLocalChatHost(context.Background(), store); err != nil {
		t.Fatalf("disable: %v", err)
	}
	cfg, err := core.LoadConfigFromFile(core.ConfigFilePath())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Models.LocalChatHost.Enable {
		t.Error("disable did not persist: enable still true after DisableLocalChatHost (the sidecar would keep serving)")
	}
	// The pinned GGUF is intentionally kept so the operator can re-enable without re-pinning.
	if cfg.Models.LocalChatHost.GGUF.Repo != "r/x" {
		t.Errorf("disable should keep the pinned GGUF for easy re-enable, got %+v", cfg.Models.LocalChatHost.GGUF)
	}
}
