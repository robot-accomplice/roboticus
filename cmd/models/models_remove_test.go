package models

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/cmd/internal/testhelp"
	"roboticus/internal/core"
	"roboticus/internal/db"

	"github.com/spf13/viper"
)

func withModelsRemoveConfig(t *testing.T, configPath string) {
	t.Helper()
	testhelp.SetViper(t, "config", configPath)
	testhelp.SetViper(t, "database.path", filepath.Join(t.TempDir(), "remove-test.db"))
	testhelp.SetViper(t, "models.primary", "primary-model")
	testhelp.SetViper(t, "models.fallbacks", []string{"fb-1", "fb-2"})
	testhelp.SetViper(t, "server.port", 18789)
	core.SetConfigFilePathOverride(configPath)
	t.Cleanup(func() {
		core.SetConfigFilePathOverride("")
	})
}

func TestModelsRemoveCmd_RemovesFallbackFromConfig(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "roboticus.toml")
	if err := os.WriteFile(configPath, []byte("[models]\nprimary = \"primary-model\"\nfallbacks = [\"fb-1\", \"fb-2\"]\n"), 0o600); err != nil {
		t.Fatalf("write config fixture: %v", err)
	}
	withModelsRemoveConfig(t, configPath)

	out := captureStdout(t, func() {
		modelsRemoveCmd.SetContext(context.Background())
		if err := modelsRemoveCmd.RunE(modelsRemoveCmd, []string{"fb-1"}); err != nil {
			t.Fatalf("models remove fallback: %v", err)
		}
	})
	if !strings.Contains(out, `Removed "fb-1" from routing configuration`) {
		t.Fatalf("output missing removal confirmation:\n%s", out)
	}

	cfg, err := core.LoadConfigFromFile(configPath)
	if err != nil {
		t.Fatalf("load config after remove: %v", err)
	}
	if cfg.Models.Primary != "primary-model" {
		t.Fatalf("primary = %q, want primary-model", cfg.Models.Primary)
	}
	if len(cfg.Models.Fallback) != 1 || cfg.Models.Fallback[0] != "fb-2" {
		t.Fatalf("fallbacks = %v, want [fb-2]", cfg.Models.Fallback)
	}
}

func TestModelsRemoveCmd_DeleteAliasWorks(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "roboticus.toml")
	if err := os.WriteFile(configPath, []byte("[models]\nprimary = \"primary-model\"\nfallbacks = [\"fb-1\"]\n"), 0o600); err != nil {
		t.Fatalf("write config fixture: %v", err)
	}
	withModelsRemoveConfig(t, configPath)

	modelsRemoveCmd.SetContext(context.Background())
	if err := modelsRemoveCmd.RunE(modelsRemoveCmd, []string{"fb-1"}); err != nil {
		t.Fatalf("models delete alias: %v", err)
	}
}

func TestModelsRemoveCmd_ResolvesAliasForConfiguredFallback(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "roboticus.toml")
	if err := os.WriteFile(configPath, []byte("[models]\nprimary = \"primary-model\"\nfallbacks = [\"ollama/phi4-mini\"]\n"), 0o600); err != nil {
		t.Fatalf("write config fixture: %v", err)
	}
	withModelsRemoveConfig(t, configPath)
	testhelp.SetViper(t, "models.fallbacks", []string{"ollama/phi4-mini"})

	modelsRemoveCmd.SetContext(context.Background())
	if err := modelsRemoveCmd.RunE(modelsRemoveCmd, []string{"ollama/phi4-mini:latest"}); err != nil {
		t.Fatalf("models remove alias: %v", err)
	}

	cfg, err := core.LoadConfigFromFile(configPath)
	if err != nil {
		t.Fatalf("load config after remove: %v", err)
	}
	if len(cfg.Models.Fallback) != 0 {
		t.Fatalf("fallbacks = %v, want empty", cfg.Models.Fallback)
	}
}

func TestModelsRemoveCmd_ScorecardOnlySuggestsReset(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "roboticus.toml")
	if err := os.WriteFile(configPath, []byte("[models]\nprimary = \"primary-model\"\nfallbacks = [\"fb-1\"]\n"), 0o600); err != nil {
		t.Fatalf("write config fixture: %v", err)
	}
	withModelsRemoveConfig(t, configPath)

	dbPath := viper.GetString("database.path")
	store, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open scorecard db: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()
	if err := db.InsertBaselineRun(ctx, store, db.BaselineRunRow{
		RunID: "run-scorecard-only", Models: []string{"ollama/phi4-mini:latest"}, Status: "completed",
	}); err != nil {
		t.Fatalf("InsertBaselineRun: %v", err)
	}
	if err := db.InsertExerciseResult(ctx, store, db.ExerciseResultRow{
		ID: "row-phi4", RunID: "run-scorecard-only", Model: "ollama/phi4-mini:latest",
		IntentClass: "TOOL_USE", Complexity: "trivial", Prompt: "p", Content: "c", Quality: 0.8, Passed: true,
	}); err != nil {
		t.Fatalf("InsertExerciseResult: %v", err)
	}

	modelsRemoveCmd.SetContext(ctx)
	err = modelsRemoveCmd.RunE(modelsRemoveCmd, []string{"ollama/phi4-mini:latest"})
	if err == nil {
		t.Fatal("expected not-found error for scorecard-only model")
	}
	if !strings.Contains(err.Error(), "models reset") {
		t.Fatalf("error should suggest models reset: %v", err)
	}
}

func TestModelsRemoveCmd_NotFound(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "roboticus.toml")
	if err := os.WriteFile(configPath, []byte("[models]\nprimary = \"primary-model\"\n"), 0o600); err != nil {
		t.Fatalf("write config fixture: %v", err)
	}
	withModelsRemoveConfig(t, configPath)

	modelsRemoveCmd.SetContext(context.Background())
	err := modelsRemoveCmd.RunE(modelsRemoveCmd, []string{"missing-model"})
	if err == nil {
		t.Fatal("expected not-found error")
	}
}

func TestModelsRemoveCmd_DoesNotUseModelsRemoveAPILoopback(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "roboticus.toml")
	if err := os.WriteFile(configPath, []byte("[models]\nprimary = \"primary-model\"\nfallbacks = [\"fb-1\", \"fb-2\"]\n"), 0o600); err != nil {
		t.Fatalf("write config fixture: %v", err)
	}
	withModelsRemoveConfig(t, configPath)

	callCount := 0
	cleanup := testhelp.SetupForbiddenLoopbackTrap(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		http.Error(w, "forbidden API loopback", http.StatusInternalServerError)
	}))
	defer cleanup()

	modelsRemoveCmd.SetContext(context.Background())
	if err := modelsRemoveCmd.RunE(modelsRemoveCmd, []string{"fb-1"}); err != nil {
		t.Fatalf("models remove local path: %v", err)
	}
	if callCount != 0 {
		t.Fatalf("models remove must not call API loopback; got %d call(s)", callCount)
	}
	updated, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read updated config: %v", err)
	}
	if strings.Contains(string(updated), "fb-1") {
		t.Fatalf("expected fb-1 to be removed from local config:\n%s", string(updated))
	}
}
