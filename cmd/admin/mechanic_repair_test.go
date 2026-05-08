package admin

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/testutil"
)

func TestRepairLocalInstallLayoutCreatesMissingDirsAndConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	cfg := core.DefaultConfig()
	cfg.Agent.Workspace = filepath.Join(home, "custom-workspace")
	cfg.Plugins.Dir = filepath.Join(home, ".roboticus", "plugins")
	cfg.Server.LogDir = filepath.Join(home, ".roboticus", "logs")
	cfg.Database.Path = filepath.Join(home, ".roboticus", "roboticus.db")
	cfg.Wallet.Path = filepath.Join(home, ".roboticus", "wallet.enc")
	configPath := filepath.Join(home, ".roboticus", "roboticus.toml")

	actions, err := repairLocalInstallLayout(cfg, configPath, true)
	if err != nil {
		t.Fatalf("repairLocalInstallLayout: %v", err)
	}
	for _, path := range []string{
		filepath.Join(home, ".roboticus"),
		cfg.Agent.Workspace,
		filepath.Join(home, ".roboticus", "skills"),
		cfg.Plugins.Dir,
		cfg.Server.LogDir,
		filepath.Join(home, ".roboticus", "data"),
	} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("expected %s to exist: %v", path, err)
		}
		if !info.IsDir() {
			t.Fatalf("%s is not a directory", path)
		}
	}
	if info, err := os.Stat(configPath); err != nil {
		t.Fatalf("expected config file to be created: %v", err)
	} else if info.Mode().Perm() != 0o600 {
		t.Fatalf("config mode = %o, want 600", info.Mode().Perm())
	}
	if !hasMechanicAction(actions, "config_file", "repaired") {
		t.Fatalf("expected repaired config_file action, got %#v", actions)
	}

	second, err := repairLocalInstallLayout(cfg, configPath, true)
	if err != nil {
		t.Fatalf("second repairLocalInstallLayout: %v", err)
	}
	if hasMechanicAction(second, "config_file", "repaired") {
		t.Fatalf("second repair should be idempotent, got %#v", second)
	}
}

func TestRepairSensitiveFilePermissionsTightensLooseFiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permission repair is not applicable on Windows")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)

	cfg := core.DefaultConfig()
	cfg.Database.Path = filepath.Join(home, ".roboticus", "roboticus.db")
	cfg.Wallet.Path = filepath.Join(home, ".roboticus", "wallet.enc")
	configPath := filepath.Join(home, ".roboticus", "roboticus.toml")
	for _, path := range []string{configPath, cfg.Database.Path, cfg.Wallet.Path, filepath.Join(home, ".roboticus", "keystore.enc")} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}

	actions := repairSensitiveFilePermissions(cfg, configPath, true)
	if !hasMechanicAction(actions, "sensitive_file_permissions", "repaired") {
		t.Fatalf("expected repaired permissions action, got %#v", actions)
	}
	for _, path := range []string{configPath, cfg.Database.Path, cfg.Wallet.Path, filepath.Join(home, ".roboticus", "keystore.enc")} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat %s: %v", path, err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("%s mode = %o, want 600", path, info.Mode().Perm())
		}
	}

	second := repairSensitiveFilePermissions(cfg, configPath, true)
	if hasMechanicAction(second, "sensitive_file_permissions", "repaired") {
		t.Fatalf("second repair should be idempotent, got %#v", second)
	}
}

func hasMechanicAction(actions []mechanicRepairAction, name, status string) bool {
	for _, action := range actions {
		if action.Name == name && action.Status == status {
			return true
		}
	}
	return false
}

func TestRepairToolchainHelpersProposesGoshInstallWithoutPrompt(t *testing.T) {
	actions := repairToolchainHelpersWithDeps(
		context.Background(),
		false,
		func(name string) (string, error) {
			if name == "go" {
				return "/usr/local/bin/go", nil
			}
			return "", errors.New("not found")
		},
		func(context.Context, string, ...string) ([]byte, error) {
			t.Fatal("non-prompted repair must not run external install command")
			return nil, nil
		},
	)
	if !hasMechanicAction(actions, "go_toolchain", "healthy") {
		t.Fatalf("expected go_toolchain healthy, got %#v", actions)
	}
	var found mechanicRepairAction
	for _, action := range actions {
		if action.Name == "gosh_scripting_engine" {
			found = action
			break
		}
	}
	if found.Status != "needs_manual_action" {
		t.Fatalf("gosh action status = %q, want needs_manual_action; actions=%#v", found.Status, actions)
	}
	if found.SuggestedCommand == "" {
		t.Fatalf("expected suggested command for missing gosh, got %#v", found)
	}
}

func TestRepairOrphanReactTracesDeletesOnlyOrphans(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	if _, err := store.ExecContext(ctx,
		`INSERT INTO pipeline_traces (id, turn_id, session_id, channel, total_ms, stages_json)
		 VALUES ('pt-live', 'turn-live', 'sess-live', 'api', 1, '[]')`); err != nil {
		t.Fatalf("insert pipeline trace: %v", err)
	}
	if _, err := store.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
		t.Fatalf("disable foreign keys: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO react_traces (id, pipeline_trace_id, react_json)
		 VALUES ('rt-live', 'pt-live', '{}'), ('rt-orphan', 'pt-missing', '{}')`); err != nil {
		t.Fatalf("insert react traces: %v", err)
	}
	if _, err := store.ExecContext(ctx, `PRAGMA foreign_keys = ON`); err != nil {
		t.Fatalf("enable foreign keys: %v", err)
	}

	deleted, err := repairOrphanReactTraces(ctx, store)
	if err != nil {
		t.Fatalf("repairOrphanReactTraces: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("deleted = %d, want 1", deleted)
	}

	var count int
	if err := store.QueryRowContext(ctx, `SELECT COUNT(*) FROM react_traces WHERE id = 'rt-live'`).Scan(&count); err != nil {
		t.Fatalf("count live trace: %v", err)
	}
	if count != 1 {
		t.Fatalf("live trace count = %d, want 1", count)
	}

	deleted, err = repairOrphanReactTraces(ctx, store)
	if err != nil {
		t.Fatalf("second repairOrphanReactTraces: %v", err)
	}
	if deleted != 0 {
		t.Fatalf("second deleted = %d, want idempotent 0", deleted)
	}
}

func TestRepairFalseCapabilityDenialMemories(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	if _, err := store.ExecContext(ctx,
		`INSERT INTO episodic_memory (id, classification, content, importance, memory_state)
		 VALUES
		   ('ep-bad', 'episode_summary', 'I cannot use the Playwright tool or browse web pages.', 8, 'active'),
		   ('ep-good', 'episode_summary', 'I used the Playwright browser tool successfully.', 8, 'active')`); err != nil {
		t.Fatalf("insert episodic memory: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO semantic_memory (id, category, key, value, confidence, memory_state)
		 VALUES
		   ('sem-bad', 'knowledge', 'I do not have capability', 'I do not have the capability to use Playwright or browse web pages.', 0.8, 'active'),
		   ('sem-good', 'knowledge', 'Playwright capability', 'Playwright browser tools are available when registered.', 0.8, 'active')`); err != nil {
		t.Fatalf("insert semantic memory: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO knowledge_facts (id, subject, relation, object, confidence)
		 VALUES
		   ('fact-bad', 'I cannot use capability', 'uses', 'Playwright browser tool', 0.75),
		   ('fact-good', 'Playwright MCP', 'uses', 'browser tools', 0.75)`); err != nil {
		t.Fatalf("insert knowledge facts: %v", err)
	}

	staled, deletedFacts, err := repairFalseCapabilityDenialMemories(ctx, store)
	if err != nil {
		t.Fatalf("repairFalseCapabilityDenialMemories: %v", err)
	}
	if staled != 2 {
		t.Fatalf("staled = %d, want 2", staled)
	}
	if deletedFacts != 1 {
		t.Fatalf("deletedFacts = %d, want 1", deletedFacts)
	}
	quarantine, err := store.ListMechanicQuarantine(ctx)
	if err != nil {
		t.Fatalf("ListMechanicQuarantine: %v", err)
	}
	if len(quarantine) != 3 {
		t.Fatalf("quarantine records = %d, want 3", len(quarantine))
	}

	var state string
	if err := store.QueryRowContext(ctx, `SELECT memory_state FROM episodic_memory WHERE id = 'ep-good'`).Scan(&state); err != nil {
		t.Fatalf("query good episodic: %v", err)
	}
	if state != "active" {
		t.Fatalf("good episodic state = %q, want active", state)
	}
	if err := store.QueryRowContext(ctx, `SELECT memory_state FROM semantic_memory WHERE id = 'sem-good'`).Scan(&state); err != nil {
		t.Fatalf("query good semantic: %v", err)
	}
	if state != "active" {
		t.Fatalf("good semantic state = %q, want active", state)
	}

	staled, deletedFacts, err = repairFalseCapabilityDenialMemories(ctx, store)
	if err != nil {
		t.Fatalf("second repairFalseCapabilityDenialMemories: %v", err)
	}
	if staled != 0 || deletedFacts != 0 {
		t.Fatalf("second repair = (%d, %d), want idempotent zeroes", staled, deletedFacts)
	}
}

func TestRepairInactiveMemoryDerivedRows(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	if _, err := store.ExecContext(ctx,
		`INSERT INTO semantic_memory (id, category, key, value, confidence, memory_state)
		 VALUES
		   ('sem-stale', 'capability', 'playwright-denial', 'I cannot use Playwright.', 0.9, 'stale'),
		   ('sem-active', 'capability', 'playwright-available', 'Playwright browser tools are available.', 0.9, 'active')`); err != nil {
		t.Fatalf("insert semantic memory: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO episodic_memory (id, classification, content, importance, memory_state)
		 VALUES
		   ('ep-stale', 'conversation', 'I cannot browse web pages.', 8, 'stale'),
		   ('ep-promoted', 'conversation', 'Used browser_navigate successfully.', 8, 'promoted')`); err != nil {
		t.Fatalf("insert episodic memory: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO memory_index (id, source_table, source_id, summary, category, confidence)
		 VALUES
		   ('idx-sem-stale', 'semantic_memory', 'sem-stale', 'I cannot use Playwright.', 'capability', 0.9),
		   ('idx-sem-active', 'semantic_memory', 'sem-active', 'Playwright browser tools are available.', 'capability', 0.9),
		   ('idx-ep-stale', 'episodic_memory', 'ep-stale', 'I cannot browse web pages.', 'conversation', 0.9),
		   ('idx-ep-promoted', 'episodic_memory', 'ep-promoted', 'Used browser_navigate successfully.', 'conversation', 0.9),
		   ('idx-sem-missing', 'semantic_memory', 'sem-missing', 'Missing semantic row should not remain.', 'capability', 0.9),
		   ('idx-ep-missing', 'episodic_memory', 'ep-missing', 'Missing episodic row should not remain.', 'conversation', 0.9)`); err != nil {
		t.Fatalf("insert memory index: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO memory_fts (content, source_table, source_id, category)
		 VALUES
		   ('Missing semantic row should not remain.', 'semantic_memory', 'sem-missing', 'capability'),
		   ('Missing episodic row should not remain.', 'episodic_memory', 'ep-missing', 'conversation')`); err != nil {
		t.Fatalf("insert manual fts rows: %v", err)
	}

	indexRows, ftsRows, err := repairInactiveMemoryDerivedRows(ctx, store)
	if err != nil {
		t.Fatalf("repairInactiveMemoryDerivedRows: %v", err)
	}
	if indexRows != 4 {
		t.Fatalf("indexRows = %d, want 4", indexRows)
	}
	if ftsRows != 4 {
		t.Fatalf("ftsRows = %d, want 4", ftsRows)
	}

	var count int
	if err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM memory_index
		  WHERE source_id IN ('sem-active', 'ep-promoted')`).Scan(&count); err != nil {
		t.Fatalf("count surviving index rows: %v", err)
	}
	if count != 2 {
		t.Fatalf("surviving active/promoted index rows = %d, want 2", count)
	}
	if err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM memory_fts
		  WHERE source_id IN ('sem-active', 'ep-promoted')`).Scan(&count); err != nil {
		t.Fatalf("count surviving fts rows: %v", err)
	}
	if count != 2 {
		t.Fatalf("surviving active/promoted fts rows = %d, want 2", count)
	}

	indexRows, ftsRows, err = repairInactiveMemoryDerivedRows(ctx, store)
	if err != nil {
		t.Fatalf("second repairInactiveMemoryDerivedRows: %v", err)
	}
	if indexRows != 0 || ftsRows != 0 {
		t.Fatalf("second repair = (%d, %d), want idempotent zeroes", indexRows, ftsRows)
	}
}

func TestRepairMechanicQuarantineRetentionPurgesExpiredRows(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	if _, err := store.ExecContext(ctx,
		`INSERT INTO knowledge_facts (id, subject, relation, object, confidence)
		 VALUES ('fact-expired', 'old', 'uses', 'browser tool', 0.75)`); err != nil {
		t.Fatalf("insert knowledge fact: %v", err)
	}
	records, err := store.QuarantineRows(ctx, db.MechanicQuarantineOptions{
		SourceTable:   "knowledge_facts",
		SourceIDs:     []string{"fact-expired"},
		Reason:        "old quarantine row",
		Diagnosis:     "retention_test",
		RetentionDays: 1,
	})
	if err != nil {
		t.Fatalf("QuarantineRows: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("records = %d, want 1", len(records))
	}

	purged, err := repairMechanicQuarantineRetention(ctx, store, time.Now().AddDate(0, 0, 2))
	if err != nil {
		t.Fatalf("repairMechanicQuarantineRetention: %v", err)
	}
	if purged != 1 {
		t.Fatalf("purged = %d, want 1", purged)
	}

	purged, err = repairMechanicQuarantineRetention(ctx, store, time.Now().AddDate(0, 0, 2))
	if err != nil {
		t.Fatalf("second repairMechanicQuarantineRetention: %v", err)
	}
	if purged != 0 {
		t.Fatalf("second purged = %d, want idempotent zero", purged)
	}
}
