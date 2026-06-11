package db

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"

	"roboticus/internal/core"
)

func testStore(t *testing.T) *Store {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.db")
	store, err := Open(dbPath)
	if err != nil {
		t.Fatalf("failed to open test store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func TestOpenAndClose(t *testing.T) {
	store := testStore(t)

	// Verify we can ping the database.
	if err := store.Ping(); err != nil {
		t.Errorf("Ping() error: %v", err)
	}
}

func TestSchemaVersion(t *testing.T) {
	store := testStore(t)

	var version int
	err := store.QueryRowContext(context.Background(),
		"SELECT MAX(version) FROM schema_version").Scan(&version)
	if err != nil {
		t.Fatalf("failed to query schema_version: %v", err)
	}

	if version < embeddedSchemaVersion {
		t.Errorf("schema version = %d, want >= %d", version, embeddedSchemaVersion)
	}
}

func TestTablesExist(t *testing.T) {
	store := testStore(t)

	expectedTables := []string{
		"sessions", "session_messages", "turns", "tool_calls",
		"policy_decisions", "working_memory", "episodic_memory",
		"semantic_memory", "procedural_memory", "relationship_memory",
		"knowledge_facts",
		"cron_jobs", "cron_runs", "transactions", "inference_costs",
		"semantic_cache", "delivery_queue", "approval_requests",
		"plugins", "embeddings", "sub_agents", "skills",
		"abuse_events", "learned_skills", "hygiene_log",
		"turn_diagnostics", "turn_diagnostic_events", "baseline_runs", "model_policies",
		"agency_decisions", "agency_evaluations", "mechanic_quarantine",
	}

	for _, table := range expectedTables {
		var name string
		err := store.QueryRowContext(context.Background(),
			"SELECT name FROM sqlite_master WHERE type='table' AND name=?", table).Scan(&name)
		if err != nil {
			t.Errorf("table %q should exist: %v", table, err)
		}
	}
}

func TestEnsureOptionalColumns_RepairsTurnDiagnosticsReplaySuppressionDrift(t *testing.T) {
	store := testStore(t)
	ctx := context.Background()

	if _, err := store.ExecContext(ctx, `ALTER TABLE turn_diagnostics RENAME TO turn_diagnostics_drifted`); err != nil {
		t.Fatalf("rename turn_diagnostics: %v", err)
	}
	if _, err := store.ExecContext(ctx, `
CREATE TABLE turn_diagnostics (
    id TEXT PRIMARY KEY,
    turn_id TEXT NOT NULL,
    session_id TEXT NOT NULL DEFAULT '',
    channel TEXT NOT NULL DEFAULT 'api',
    status TEXT NOT NULL DEFAULT 'ok',
    final_model TEXT,
    final_provider TEXT,
    total_ms INTEGER NOT NULL DEFAULT 0,
    inference_attempts INTEGER NOT NULL DEFAULT 0,
    fallback_count INTEGER NOT NULL DEFAULT 0,
    tool_call_count INTEGER NOT NULL DEFAULT 0,
    guard_retry_count INTEGER NOT NULL DEFAULT 0,
    verifier_retry_count INTEGER NOT NULL DEFAULT 0,
    request_messages INTEGER NOT NULL DEFAULT 0,
    request_tools INTEGER NOT NULL DEFAULT 0,
    request_approx_tokens INTEGER NOT NULL DEFAULT 0,
    context_pressure TEXT,
    resource_pressure TEXT,
    primary_diagnosis TEXT,
    diagnosis_confidence REAL NOT NULL DEFAULT 0,
    user_narrative TEXT,
    operator_narrative TEXT,
    recommendations_json TEXT,
    created_at TEXT NOT NULL DEFAULT (datetime('now'))
)`); err != nil {
		t.Fatalf("create drifted turn_diagnostics: %v", err)
	}
	if _, err := store.ExecContext(ctx, `DROP TABLE turn_diagnostics_drifted`); err != nil {
		t.Fatalf("drop original turn_diagnostics: %v", err)
	}

	if err := store.ensureOptionalColumns(); err != nil {
		t.Fatalf("ensureOptionalColumns: %v", err)
	}

	if exists, err := store.columnExists("turn_diagnostics", "replay_suppression_count"); err != nil {
		t.Fatalf("columnExists: %v", err)
	} else if !exists {
		t.Fatal("expected replay_suppression_count compatibility column")
	}
	if _, err := store.ExecContext(ctx, `
		INSERT INTO turn_diagnostics (id, turn_id, replay_suppression_count)
		VALUES ('diag-drift', 'turn-drift', 2)
	`); err != nil {
		t.Fatalf("insert with replay_suppression_count: %v", err)
	}
}

func TestInTx(t *testing.T) {
	store := testStore(t)
	ctx := context.Background()

	// Verify a successful transaction commits.
	err := store.InTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("INSERT INTO identity (key, value) VALUES ('test_key', 'test_value')")
		return err
	})
	if err != nil {
		t.Fatalf("InTx() error: %v", err)
	}

	// Verify the row was committed.
	var val string
	err = store.QueryRowContext(ctx, "SELECT value FROM identity WHERE key = 'test_key'").Scan(&val)
	if err != nil {
		t.Fatalf("row should exist after commit: %v", err)
	}
	if val != "test_value" {
		t.Errorf("value = %q, want %q", val, "test_value")
	}
}

func TestOpen_RepairsLegacyTreasuryStateShape(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "legacy.db")

	rawDB, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatalf("sql.Open legacy db: %v", err)
	}
	_, err = rawDB.Exec(`
CREATE TABLE schema_version (
	version INTEGER NOT NULL,
	applied_at TEXT NOT NULL DEFAULT (datetime('now'))
);
INSERT INTO schema_version (version) VALUES (30);
CREATE TABLE treasury_state (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	usdc_balance REAL NOT NULL DEFAULT 0.0,
	native_balance REAL NOT NULL DEFAULT 0.0
);`)
	if err != nil {
		_ = rawDB.Close()
		t.Fatalf("seed legacy db: %v", err)
	}
	if err := rawDB.Close(); err != nil {
		t.Fatalf("close legacy db: %v", err)
	}

	store, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open legacy db: %v", err)
	}
	defer func() { _ = store.Close() }()

	requiredColumns := []string{
		"atoken_balance",
		"survival_tier",
		"updated_at",
		"last_deposit_at",
		"last_withdrawal_at",
	}
	for _, column := range requiredColumns {
		exists, err := store.columnExists("treasury_state", column)
		if err != nil {
			t.Fatalf("columnExists(treasury_state.%s): %v", column, err)
		}
		if !exists {
			t.Fatalf("treasury_state missing repaired column %q", column)
		}
	}

	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO wallet_balances (symbol, name, balance, contract, decimals, is_native, updated_at)
		 VALUES ('USDC', 'USD Coin', 11.5, '', 6, 0, datetime('now')),
		        ('ETH', 'Ethereum', 2.0, '', 18, 1, datetime('now')),
		        ('aUSDC', 'Aave USDC', 3.25, '', 6, 0, datetime('now'))`); err != nil {
		t.Fatalf("seed wallet_balances: %v", err)
	}

	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO treasury_state (id, usdc_balance, native_balance, atoken_balance, survival_tier, updated_at)
		 VALUES (1, ?, ?, ?, ?, datetime('now'))
		 ON CONFLICT(id) DO UPDATE SET
		   usdc_balance = excluded.usdc_balance,
		   native_balance = excluded.native_balance,
		   atoken_balance = excluded.atoken_balance,
		   survival_tier = excluded.survival_tier,
		   updated_at = datetime('now')`,
		11.5, 2.0, 3.25, core.SurvivalTierStable.String(),
	); err != nil {
		t.Fatalf("write repaired treasury_state: %v", err)
	}

	var usdc, native, atoken float64
	var tier string
	if err := store.QueryRowContext(context.Background(),
		`SELECT usdc_balance, native_balance, atoken_balance, survival_tier FROM treasury_state WHERE id = 1`,
	).Scan(&usdc, &native, &atoken, &tier); err != nil {
		t.Fatalf("query repaired treasury_state: %v", err)
	}
	if usdc != 11.5 || native != 2.0 || atoken != 3.25 {
		t.Fatalf("unexpected repaired treasury balances: usdc=%v native=%v atoken=%v", usdc, native, atoken)
	}
	if tier != core.SurvivalTierStable.String() {
		t.Fatalf("survival_tier = %q, want %q", tier, core.SurvivalTierStable.String())
	}
}

func TestOpen_RepairsLegacyTaskEventsPayloadShape(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "legacy-task-events.db")

	rawDB, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatalf("sql.Open legacy db: %v", err)
	}
	_, err = rawDB.Exec(`
CREATE TABLE schema_version (
	version INTEGER NOT NULL,
	applied_at TEXT NOT NULL DEFAULT (datetime('now'))
);
INSERT INTO schema_version (version) VALUES (30);
CREATE TABLE task_events (
	id TEXT PRIMARY KEY,
	task_id TEXT NOT NULL,
	parent_task_id TEXT,
	assigned_to TEXT,
	event_type TEXT NOT NULL,
	summary TEXT,
	detail_json TEXT,
	percentage REAL,
	retry_count INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL DEFAULT (datetime('now'))
);`)
	if err != nil {
		_ = rawDB.Close()
		t.Fatalf("seed legacy task_events db: %v", err)
	}
	if err := rawDB.Close(); err != nil {
		t.Fatalf("close legacy db: %v", err)
	}

	store, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open legacy task_events db: %v", err)
	}
	defer func() { _ = store.Close() }()

	exists, err := store.columnExists("task_events", "payload_json")
	if err != nil {
		t.Fatalf("columnExists(task_events.payload_json): %v", err)
	}
	if !exists {
		t.Fatal("task_events missing repaired payload_json column")
	}

	repo := NewTaskEventsRepository(store)
	if err := repo.Append(context.Background(), TaskEventRow{
		ID:          "evt-legacy-repair",
		TaskID:      "task-legacy-repair",
		EventType:   "created",
		PayloadJSON: `{"status":"ok"}`,
	}); err != nil {
		t.Fatalf("append repaired task event: %v", err)
	}

	events, err := repo.ListRecent(context.Background(), "task-legacy-repair", 1)
	if err != nil {
		t.Fatalf("list repaired task events: %v", err)
	}
	if len(events) != 1 || events[0].PayloadJSON != `{"status":"ok"}` {
		t.Fatalf("unexpected repaired task event rows: %+v", events)
	}
}

func TestOpen_RepairsLegacyTaskEventsEventTypeConstraint(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "legacy-task-events-check.db")

	rawDB, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatalf("sql.Open legacy db: %v", err)
	}
	_, err = rawDB.Exec(`
CREATE TABLE schema_version (
	version INTEGER NOT NULL,
	applied_at TEXT NOT NULL DEFAULT (datetime('now'))
);
INSERT INTO schema_version (version) VALUES (30);
CREATE TABLE task_events (
	id TEXT PRIMARY KEY,
	task_id TEXT NOT NULL,
	parent_task_id TEXT,
	assigned_to TEXT,
	event_type TEXT NOT NULL CHECK (event_type IN ('pending', 'assigned', 'running', 'progress', 'completed', 'failed', 'cancelled', 'retry')),
	payload_json TEXT NOT NULL DEFAULT '{}',
	created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
INSERT INTO task_events (id, task_id, event_type, payload_json)
VALUES ('evt-old', 'task-old', 'pending', '{"old":true}');`)
	if err != nil {
		_ = rawDB.Close()
		t.Fatalf("seed legacy task_events constrained db: %v", err)
	}
	if err := rawDB.Close(); err != nil {
		t.Fatalf("close legacy db: %v", err)
	}

	store, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open legacy constrained task_events db: %v", err)
	}
	defer func() { _ = store.Close() }()

	repo := NewTaskEventsRepository(store)
	if err := repo.Append(context.Background(), TaskEventRow{
		ID:          "evt-workflow-completed",
		TaskID:      "task-old",
		EventType:   "workflow_completed",
		PayloadJSON: `{"summary":"ok"}`,
	}); err != nil {
		t.Fatalf("append current workflow event after repair: %v", err)
	}

	events, err := repo.ListRecent(context.Background(), "task-old", 10)
	if err != nil {
		t.Fatalf("list repaired constrained task events: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("event count = %d, want 2: %+v", len(events), events)
	}
	seen := map[string]bool{}
	for _, event := range events {
		seen[event.EventType] = true
	}
	if !seen["workflow_completed"] || !seen["pending"] {
		t.Fatalf("unexpected event types after repair: %+v", events)
	}
}

func TestIsSubagentName(t *testing.T) {
	store := testStore(t)
	ctx := context.Background()

	if _, err := store.ExecContext(ctx,
		`INSERT INTO sub_agents (id, name, model, role, enabled) VALUES ('sa-1', 'automation_scripting', 'auto', 'subagent', 1)`); err != nil {
		t.Fatalf("seed sub_agents: %v", err)
	}

	got, err := IsSubagentName(ctx, store, "automation_scripting")
	if err != nil {
		t.Fatalf("IsSubagentName(subagent): %v", err)
	}
	if !got {
		t.Fatal("expected registered subagent name to resolve true")
	}

	got, err = IsSubagentName(ctx, store, "default")
	if err != nil {
		t.Fatalf("IsSubagentName(orchestrator): %v", err)
	}
	if got {
		t.Fatal("expected non-subagent name to resolve false")
	}
}
