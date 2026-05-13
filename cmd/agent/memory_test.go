package agent

import (
	"net/http"
	"path/filepath"
	"roboticus/cmd/internal/testhelp"
	"roboticus/internal/db"
	"testing"

	"github.com/spf13/viper"
)

func TestMemoryReadCmds_DoNotUseMemoryAPILoopback(t *testing.T) {
	configureMemoryTestDB(t, seedMemoryRows)

	apiCalls := 0
	cleanup := testhelp.SetupForbiddenLoopbackTrap(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiCalls++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer cleanup()

	if err := memoryWorkingCmd.RunE(memoryWorkingCmd, nil); err != nil {
		t.Fatalf("memory working: %v", err)
	}
	if err := memoryEpisodicCmd.RunE(memoryEpisodicCmd, nil); err != nil {
		t.Fatalf("memory episodic: %v", err)
	}
	if err := memorySemanticCmd.RunE(memorySemanticCmd, nil); err != nil {
		t.Fatalf("memory semantic: %v", err)
	}
	if err := memorySearchCmd.RunE(memorySearchCmd, []string{"robotics"}); err != nil {
		t.Fatalf("memory search: %v", err)
	}
	if err := memoryStatsCmd.RunE(memoryStatsCmd, nil); err != nil {
		t.Fatalf("memory stats: %v", err)
	}
	if err := memoryConsolidateCmd.RunE(memoryConsolidateCmd, nil); err != nil {
		t.Fatalf("memory consolidate: %v", err)
	}
	if err := memoryReindexCmd.RunE(memoryReindexCmd, nil); err != nil {
		t.Fatalf("memory reindex: %v", err)
	}
	if apiCalls != 0 {
		t.Fatalf("memory commands made %d API call(s), want 0", apiCalls)
	}
}

func TestMemoryReadCmds_LocalStore(t *testing.T) {
	configureMemoryTestDB(t, seedMemoryRows)

	if err := memoryWorkingCmd.Flags().Set("session", "s1"); err != nil {
		t.Fatalf("set session flag: %v", err)
	}
	defer func() { _ = memoryWorkingCmd.Flags().Set("session", "") }()
	if err := memoryWorkingCmd.RunE(memoryWorkingCmd, nil); err != nil {
		t.Fatalf("memory working: %v", err)
	}
	if err := memoryEpisodicCmd.RunE(memoryEpisodicCmd, nil); err != nil {
		t.Fatalf("memory episodic: %v", err)
	}
	if err := memorySemanticCmd.Flags().Set("category", "facts"); err != nil {
		t.Fatalf("set category flag: %v", err)
	}
	defer func() { _ = memorySemanticCmd.Flags().Set("category", "") }()
	if err := memorySemanticCmd.RunE(memorySemanticCmd, nil); err != nil {
		t.Fatalf("memory semantic: %v", err)
	}
}

func TestMemorySearchCmd_LocalStore(t *testing.T) {
	configureMemoryTestDB(t, seedMemoryRows)
	data, err := readLocalMemorySearch(t.Context(), "robotics", 20)
	if err != nil {
		t.Fatalf("read local memory search: %v", err)
	}
	results, _ := data["results"].([]map[string]any)
	if len(results) == 0 {
		t.Fatal("expected memory search results")
	}
	if err := memorySearchCmd.RunE(memorySearchCmd, []string{"robotics"}); err != nil {
		t.Fatalf("memory search command: %v", err)
	}
}

func TestMemoryStatsCmd_LocalStore(t *testing.T) {
	configureMemoryTestDB(t, seedMemoryRows)
	data, err := readLocalMemoryStats(t.Context(), 24)
	if err != nil {
		t.Fatalf("read local memory stats: %v", err)
	}
	counts := memoryCountMap(data["entry_counts"])
	if counts["working"] != 1 || counts["episodic"] != 1 || counts["semantic"] != 1 {
		t.Fatalf("unexpected memory counts: %#v", counts)
	}
	if err := memoryStatsCmd.RunE(memoryStatsCmd, nil); err != nil {
		t.Fatalf("memory stats command: %v", err)
	}
}

func TestMemoryReindexCmd_LocalStore(t *testing.T) {
	configureMemoryTestDB(t, seedReindexableMemoryRows)
	data, err := runLocalMemoryReindex(t.Context())
	if err != nil {
		t.Fatalf("run local memory reindex: %v", err)
	}
	if data["source"] != "local_memory_reindex" {
		t.Fatalf("unexpected reindex source: %#v", data)
	}
	if data["skipped_reason"] != "" {
		t.Fatalf("reindex skipped unexpectedly: %#v", data)
	}
	if int64Value(data["cleared"]) != 1 {
		t.Fatalf("reindex cleared = %#v, want 1", data["cleared"])
	}
	if int64Value(data["indexed"]) < 2 {
		t.Fatalf("reindex indexed = %#v, want at least 2", data["indexed"])
	}
}

func TestMemoryConsolidateCmd_LocalStore(t *testing.T) {
	configureMemoryTestDB(t, seedReindexableMemoryRows)
	data, err := runLocalMemoryConsolidation(t.Context())
	if err != nil {
		t.Fatalf("run local memory consolidation: %v", err)
	}
	if data["source"] != "local_memory_curation" {
		t.Fatalf("unexpected consolidation source: %#v", data)
	}
	if int64Value(data["indexed"]) < 2 {
		t.Fatalf("consolidation indexed = %#v, want at least 2", data["indexed"])
	}
}

func configureMemoryTestDB(t *testing.T, seed func(*testing.T, *db.Store)) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "memory.db")
	old := viper.GetString("database.path")
	oldPort := viper.GetInt("server.port")
	viper.Set("database.path", dbPath)
	viper.Set("server.port", 18789)
	t.Cleanup(func() {
		viper.Set("database.path", old)
		viper.Set("server.port", oldPort)
	})
	store, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open memory db: %v", err)
	}
	if seed != nil {
		seed(t, store)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close memory db: %v", err)
	}
}

func seedMemoryRows(t *testing.T, store *db.Store) {
	t.Helper()
	statements := []string{
		`INSERT INTO sessions (id, agent_id, scope_key, status, nickname)
		 VALUES ('s1', 'default', 'test', 'active', 'Duncan')`,
		`INSERT INTO turns (id, session_id, tokens_in, tokens_out, cost, model)
		 VALUES ('turn-with-memory', 's1', 10, 5, 0.01, 'test-model')`,
		`INSERT INTO turns (id, session_id, tokens_in, tokens_out, cost, model)
		 VALUES ('turn-without-memory', 's1', 10, 5, 0.01, 'test-model')`,
		`INSERT INTO working_memory (id, session_id, entry_type, content, importance)
		 VALUES ('wm1', 's1', 'note', 'robotics working fact', 8)`,
		`INSERT INTO episodic_memory (id, classification, content, importance)
		 VALUES ('em1', 'task', 'robotics episodic fact', 7)`,
		`INSERT INTO semantic_memory (id, category, key, value, confidence)
		 VALUES ('sm1', 'facts', 'robotics', 'robotics semantic fact', 0.9)`,
		`INSERT INTO context_snapshots (turn_id, complexity_level, token_budget, system_prompt_tokens, memory_tokens, history_tokens, history_depth, model)
		 VALUES ('turn-with-memory', 'L1', 1000, 100, 50, 100, 3, 'test-model')`,
		`INSERT INTO context_snapshots (turn_id, complexity_level, token_budget, system_prompt_tokens, memory_tokens, history_tokens, history_depth, model)
		 VALUES ('turn-without-memory', 'L1', 1000, 100, 0, 100, 3, 'test-model')`,
		`INSERT INTO turn_feedback (id, turn_id, session_id, grade, source)
		 VALUES ('fb1', 'turn-with-memory', 's1', 5, 'test')`,
		`INSERT INTO turn_feedback (id, turn_id, session_id, grade, source)
		 VALUES ('fb2', 'turn-without-memory', 's1', 3, 'test')`,
	}
	for _, stmt := range statements {
		if _, err := store.ExecContext(t.Context(), stmt); err != nil {
			t.Fatalf("seed memory statement failed: %v\n%s", err, stmt)
		}
	}
}

func seedReindexableMemoryRows(t *testing.T, store *db.Store) {
	t.Helper()
	seedMemoryRows(t, store)
	statements := []string{
		`UPDATE sessions SET status = 'archived', updated_at = datetime('now', '-10 seconds') WHERE id = 's1'`,
		`INSERT INTO memory_index (id, source_table, source_id, summary, confidence)
		 VALUES ('stale-index', 'semantic_memory', 'missing', 'stale', 0.1)`,
	}
	for _, stmt := range statements {
		if _, err := store.ExecContext(t.Context(), stmt); err != nil {
			t.Fatalf("seed reindexable memory statement failed: %v\n%s", err, stmt)
		}
	}
}
