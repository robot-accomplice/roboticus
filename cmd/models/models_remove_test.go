package models

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/db"

	"github.com/spf13/viper"
)

func withModelsRemoveConfig(t *testing.T, configPath string) {
	t.Helper()
	oldConfig := viper.GetString("config")
	oldDB := viper.GetString("database.path")
	oldPrimary := viper.GetString("models.primary")
	oldFallbacks := viper.GetStringSlice("models.fallbacks")
	oldPort := viper.GetInt("server.port")
	viper.Set("config", configPath)
	viper.Set("database.path", filepath.Join(t.TempDir(), "remove-test.db"))
	viper.Set("models.primary", "primary-model")
	viper.Set("models.fallbacks", []string{"fb-1", "fb-2"})
	viper.Set("server.port", 18789)
	core.SetConfigFilePathOverride(configPath)
	t.Cleanup(func() {
		viper.Set("config", oldConfig)
		viper.Set("database.path", oldDB)
		viper.Set("models.primary", oldPrimary)
		viper.Set("models.fallbacks", oldFallbacks)
		viper.Set("server.port", oldPort)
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
	viper.Set("models.fallbacks", []string{"ollama/phi4-mini"})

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
	src, err := os.ReadFile("models_remove.go")
	if err != nil {
		t.Fatalf("read models_remove.go: %v", err)
	}
	text := string(src)
	for _, banned := range []string{
		`APIPost("/api/models/remove"`,
		`APIDelete("/api/models`,
	} {
		if strings.Contains(text, banned) {
			t.Fatalf("models remove retained API loopback %q", banned)
		}
	}
	if !strings.Contains(text, "core.RemoveModelFromRouting") {
		t.Fatal("models remove missing local config removal seam")
	}
}
