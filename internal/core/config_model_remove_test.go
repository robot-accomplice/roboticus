package core_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/testutil"
)

func TestRemoveModelFromRouting_RemovesFallbackPreservesPrimary(t *testing.T) {
	store := testutil.TempStore(t)
	testutil.SetHome(t, t.TempDir())
	if err := os.MkdirAll(filepath.Dir(core.ConfigFilePath()), 0o700); err != nil {
		t.Fatal(err)
	}
	initial := "[models]\nprimary = \"primary-model\"\nfallbacks = [\"fb-1\", \"fb-2\"]\n"
	if err := os.WriteFile(core.ConfigFilePath(), []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := core.RemoveModelFromRouting(context.Background(), store, "fb-1"); err != nil {
		t.Fatalf("remove fallback: %v", err)
	}

	cfg, err := core.LoadConfigFromFile(core.ConfigFilePath())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Models.Primary != "primary-model" {
		t.Errorf("primary changed unexpectedly: %q", cfg.Models.Primary)
	}
	if len(cfg.Models.Fallback) != 1 || cfg.Models.Fallback[0] != "fb-2" {
		t.Errorf("fallbacks = %v, want [fb-2]", cfg.Models.Fallback)
	}
}

func TestRemoveModelFromRouting_PromotesFallbackWhenRemovingPrimary(t *testing.T) {
	store := testutil.TempStore(t)
	testutil.SetHome(t, t.TempDir())
	if err := os.MkdirAll(filepath.Dir(core.ConfigFilePath()), 0o700); err != nil {
		t.Fatal(err)
	}
	initial := "[models]\nprimary = \"primary-model\"\nfallbacks = [\"fb-1\", \"fb-2\"]\n"
	if err := os.WriteFile(core.ConfigFilePath(), []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := core.RemoveModelFromRouting(context.Background(), store, "primary-model"); err != nil {
		t.Fatalf("remove primary: %v", err)
	}

	cfg, err := core.LoadConfigFromFile(core.ConfigFilePath())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Models.Primary != "fb-1" {
		t.Errorf("primary = %q, want fb-1", cfg.Models.Primary)
	}
	if len(cfg.Models.Fallback) != 1 || cfg.Models.Fallback[0] != "fb-2" {
		t.Errorf("fallbacks = %v, want [fb-2]", cfg.Models.Fallback)
	}
}

// A model listed as BOTH primary and a fallback entry must be PURGED everywhere, not
// left routing. The old `else if` skipped the fallback scan whenever model==primary,
// so the removed model survived (still primary in repro A, still a fallback in repro B)
// while remove still reported success — a Rule-13 silent false removal.
func TestRemoveModelFromRouting_PurgesModelThatIsPrimaryAndFallback(t *testing.T) {
	cases := []struct {
		name      string
		fallbacks string // TOML array literal
		wantPrim  string
	}{
		{"primary also first fallback", "[\"X\", \"Y\"]", "Y"},
		{"primary also later fallback", "[\"Y\", \"X\"]", "Y"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := testutil.TempStore(t)
			testutil.SetHome(t, t.TempDir())
			if err := os.MkdirAll(filepath.Dir(core.ConfigFilePath()), 0o700); err != nil {
				t.Fatal(err)
			}
			initial := "[models]\nprimary = \"X\"\nfallbacks = " + tc.fallbacks + "\n"
			if err := os.WriteFile(core.ConfigFilePath(), []byte(initial), 0o600); err != nil {
				t.Fatal(err)
			}

			if _, err := core.RemoveModelFromRouting(context.Background(), store, "X"); err != nil {
				t.Fatalf("remove X: %v", err)
			}

			cfg, err := core.LoadConfigFromFile(core.ConfigFilePath())
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Models.Primary != tc.wantPrim {
				t.Errorf("primary = %q, want %q (removed model still primary?)", cfg.Models.Primary, tc.wantPrim)
			}
			for _, fb := range cfg.Models.Fallback {
				if fb == "X" {
					t.Errorf("removed model X survives in fallbacks %v", cfg.Models.Fallback)
				}
			}
		})
	}
}

func TestRemoveModelFromRouting_RejectsRemovingOnlyModel(t *testing.T) {
	store := testutil.TempStore(t)
	testutil.SetHome(t, t.TempDir())
	if err := os.MkdirAll(filepath.Dir(core.ConfigFilePath()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(core.ConfigFilePath(), []byte("[models]\nprimary = \"only-model\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := core.RemoveModelFromRouting(context.Background(), store, "only-model")
	if err == nil {
		t.Fatal("expected error removing sole primary model")
	}
}

func TestRemoveModelFromRouting_ClearsPerModelSettings(t *testing.T) {
	store := testutil.TempStore(t)
	testutil.SetHome(t, t.TempDir())
	if err := os.MkdirAll(filepath.Dir(core.ConfigFilePath()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(core.ConfigFilePath(), []byte("[models]\nprimary = \"primary-model\"\nfallbacks = [\"fb-1\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	patch := map[string]any{
		"models": map[string]any{
			"primary":   "primary-model",
			"fallbacks": []any{"fb-1"},
			"policy": map[string]any{
				"fb-1": map[string]any{"state": "blocked"},
			},
			"role_eligibility": map[string]any{
				"fb-1": map[string]any{"orchestrator": false, "subagent": true},
			},
			"model_overrides": map[string]any{
				"fb-1": map[string]any{"provider": "openai"},
			},
			"timeouts": map[string]any{
				"fb-1": 180,
			},
			"routing": map[string]any{
				"blocked_models": []any{"fb-1"},
			},
		},
	}
	if _, err := core.ApplyConfigPatch(context.Background(), store, patch); err != nil {
		t.Fatalf("seed per-model settings: %v", err)
	}

	if _, err := core.RemoveModelFromRouting(context.Background(), store, "fb-1"); err != nil {
		t.Fatalf("remove model with per-model settings: %v", err)
	}

	cfg, err := core.LoadConfigFromFile(core.ConfigFilePath())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg.Models.Policy["fb-1"]; ok {
		t.Error("policy entry for fb-1 was not removed")
	}
	if _, ok := cfg.Models.RoleEligibility["fb-1"]; ok {
		t.Error("role_eligibility entry for fb-1 was not removed")
	}
	if _, ok := cfg.Models.ModelOverrides["fb-1"]; ok {
		t.Error("model_overrides entry for fb-1 was not removed")
	}
	if _, ok := cfg.Models.Timeouts["fb-1"]; ok {
		t.Error("timeouts entry for fb-1 was not removed")
	}
	if len(cfg.Models.Routing.BlockedModels) != 0 {
		t.Errorf("blocked_models = %v, want empty", cfg.Models.Routing.BlockedModels)
	}
}

func TestRemoveModelFromRouting_ClearsCanaryModel(t *testing.T) {
	store := testutil.TempStore(t)
	testutil.SetHome(t, t.TempDir())
	if err := os.MkdirAll(filepath.Dir(core.ConfigFilePath()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(core.ConfigFilePath(), []byte("[models]\nprimary = \"primary-model\"\nfallbacks = [\"fb-1\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	patch := map[string]any{
		"models": map[string]any{
			"primary":   "primary-model",
			"fallbacks": []any{"fb-1"},
			"routing": map[string]any{
				"canary_model":    "fb-1",
				"canary_fraction": 0.1,
			},
		},
	}
	if _, err := core.ApplyConfigPatch(context.Background(), store, patch); err != nil {
		t.Fatalf("seed canary settings: %v", err)
	}

	if _, err := core.RemoveModelFromRouting(context.Background(), store, "fb-1"); err != nil {
		t.Fatalf("remove canary model: %v", err)
	}

	cfg, err := core.LoadConfigFromFile(core.ConfigFilePath())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Models.Routing.CanaryModel != "" {
		t.Errorf("canary_model = %q, want empty", cfg.Models.Routing.CanaryModel)
	}
	if cfg.Models.Routing.CanaryFraction != 0 {
		t.Errorf("canary_fraction = %v, want 0", cfg.Models.Routing.CanaryFraction)
	}
}

func TestRemoveModelFromRouting_PreservesOtherModelsConfig(t *testing.T) {
	store := testutil.TempStore(t)
	testutil.SetHome(t, t.TempDir())
	if err := os.MkdirAll(filepath.Dir(core.ConfigFilePath()), 0o700); err != nil {
		t.Fatal(err)
	}
	initial := `[models]
primary = "primary-model"
fallbacks = ["fb-1", "fb-2"]

[models.local_chat_host]
enable = true

[models.local_chat_host.gguf]
repo = "r/x"
revision = "rev"
file = "m.gguf"
sha256 = "abc"
size = 42
`
	if err := os.WriteFile(core.ConfigFilePath(), []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := core.RemoveModelFromRouting(context.Background(), store, "fb-1"); err != nil {
		t.Fatalf("remove fallback: %v", err)
	}

	cfg, err := core.LoadConfigFromFile(core.ConfigFilePath())
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Models.LocalChatHost.Enable || cfg.Models.LocalChatHost.GGUF.Repo != "r/x" {
		t.Errorf("local chat host was clobbered: %+v", cfg.Models.LocalChatHost)
	}
}

func TestRemoveModelFromRouting_NotFound(t *testing.T) {
	store := testutil.TempStore(t)
	testutil.SetHome(t, t.TempDir())
	if err := os.MkdirAll(filepath.Dir(core.ConfigFilePath()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(core.ConfigFilePath(), []byte("[models]\nprimary = \"primary-model\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := core.RemoveModelFromRouting(context.Background(), store, "missing-model")
	if err == nil {
		t.Fatal("expected not-found error")
	}
}

func TestModelOverride_RejectsRemovedTuningKeysAndKeepsProvider(t *testing.T) {
	dir := t.TempDir()
	for _, field := range []string{"max_tokens = 4096", "temperature = 0.7", "top_p = 0.9", "timeout_seconds = 180"} {
		keyName := strings.Split(field, " ")[0]
		p := filepath.Join(dir, keyName+".toml")
		raw := "[models]\nprimary = \"openai/gpt-4o\"\n[models.model_overrides.\"gpt-4o\"]\n" + field + "\n"
		if err := os.WriteFile(p, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := core.LoadConfigFromFile(p); err == nil {
			t.Fatalf("expected removed key %s to fail config load, got nil", keyName)
		} else if !strings.Contains(err.Error(), keyName) {
			t.Fatalf("expected error to name %q, got: %v", keyName, err)
		}
	}

	okPath := filepath.Join(dir, "ok.toml")
	okRaw := "[models]\nprimary = \"openai/gpt-4o\"\n[models.model_overrides.\"gpt-4o\"]\nprovider = \"openai\"\n[models.timeouts]\n\"gpt-4o\" = 90\n"
	if err := os.WriteFile(okPath, []byte(okRaw), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := core.LoadConfigFromFile(okPath)
	if err != nil {
		t.Fatalf("valid provider override + timeouts failed: %v", err)
	}
	if got := cfg.Models.ResolveModelProvider("gpt-4o"); got != "openai" {
		t.Fatalf("ResolveModelProvider = %q, want openai", got)
	}
	if got := cfg.Models.ResolveModelTimeout("gpt-4o"); got != 90 {
		t.Fatalf("ResolveModelTimeout = %d, want 90", got)
	}
}
