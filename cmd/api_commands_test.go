package cmd

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/db"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

// setupMockAPI creates a mock server for API command tests.
// It returns the server and a cleanup function.
func setupMockAPI(t *testing.T, handler http.Handler) func() {
	t.Helper()
	server := httptest.NewServer(handler)
	port := strings.TrimPrefix(server.URL, "http://127.0.0.1:")
	oldPort := viper.GetInt("server.port")
	oldDB := viper.GetString("database.path")
	viper.Set("server.port", port)
	viper.Set("database.path", filepath.Join(t.TempDir(), "api-command.db"))
	return func() {
		viper.Set("server.port", oldPort)
		restoreAPITestDatabasePath(oldDB)
		server.Close()
	}
}

func restoreAPITestDatabasePath(old string) {
	if strings.TrimSpace(old) == "" {
		viper.Set("database.path", core.DefaultConfig().Database.Path)
		return
	}
	viper.Set("database.path", old)
}

func jsonHandler(data any) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(data)
	}
}

// findSubCmd looks up a subcommand path like "cron list" on rootCmd.
func findSubCmd(t *testing.T, path ...string) *cobra.Command {
	t.Helper()
	cmd := rootCmd
	for _, name := range path {
		var found *cobra.Command
		for _, sub := range cmd.Commands() {
			if sub.Name() == name {
				found = sub
				break
			}
		}
		if found == nil {
			t.Fatalf("subcommand %q not found under %q", name, cmd.Name())
		}
		cmd = found
	}
	return cmd
}

func TestCronListCmd_WithMockServer(t *testing.T) {
	cleanup := setupMockAPI(t, jsonHandler(map[string]any{
		"jobs": []any{
			map[string]any{"id": "1", "name": "test-job", "schedule_expr": "*/5 * * * *", "enabled": true},
		},
	}))
	defer cleanup()

	cmd := findSubCmd(t, "cron", "list")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("cron list: %v", err)
	}
}

func TestCronListCmd_Empty(t *testing.T) {
	cleanup := setupMockAPI(t, jsonHandler(map[string]any{
		"jobs": []any{},
	}))
	defer cleanup()

	cmd := findSubCmd(t, "cron", "list")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("cron list empty: %v", err)
	}
}

func TestCronHistoryCmd_WithMockServer(t *testing.T) {
	cleanup := setupMockAPI(t, jsonHandler(map[string]any{
		"runs": []any{},
	}))
	defer cleanup()

	cmd := findSubCmd(t, "cron", "history")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("cron history: %v", err)
	}
}

func TestSessionsListCmd_WithMockServer(t *testing.T) {
	configureAPITestSessionsDB(t, true)

	cmd := findSubCmd(t, "sessions", "list")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("sessions list: %v", err)
	}
}

func TestSessionsListCmd_Empty(t *testing.T) {
	configureAPITestSessionsDB(t, false)

	cmd := findSubCmd(t, "sessions", "list")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("sessions list empty: %v", err)
	}
}

func configureAPITestSessionsDB(t *testing.T, seed bool) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "sessions.db")
	oldDB := viper.GetString("database.path")
	oldPort := viper.GetInt("server.port")
	viper.Set("database.path", dbPath)
	viper.Set("server.port", 18789)
	t.Cleanup(func() {
		restoreAPITestDatabasePath(oldDB)
		viper.Set("server.port", oldPort)
	})
	store, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open sessions db: %v", err)
	}
	if seed {
		_, err = store.ExecContext(t.Context(),
			`INSERT INTO sessions (id, agent_id, scope_key, status, nickname)
			 VALUES ('s1', 'default', 'test', 'active', 'Bot')`)
		if err != nil {
			t.Fatalf("insert session: %v", err)
		}
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close sessions db: %v", err)
	}
}

func TestChannelsListCmd_WithMockServer(t *testing.T) {
	cleanup := setupMockAPI(t, jsonHandler(map[string]any{
		"channels": []any{
			map[string]any{"platform": "slack", "status": "ok", "message_count": float64(42)},
		},
	}))
	defer cleanup()

	cmd := findSubCmd(t, "channels", "list")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("channels list: %v", err)
	}
}

func TestChannelsDeadLetterCmd_WithMockServer(t *testing.T) {
	cleanup := setupMockAPI(t, jsonHandler(map[string]any{
		"entries": []any{},
	}))
	defer cleanup()

	cmd := findSubCmd(t, "channels", "dead-letter")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("channels dead-letter: %v", err)
	}
}

func TestChannelsDeadLetterCmd_WithEntries(t *testing.T) {
	cleanup := setupMockAPI(t, jsonHandler(map[string]any{
		"entries": []any{
			map[string]any{"timestamp": "2026-01-01T00:00:00Z", "platform": "slack", "error": "timeout"},
		},
	}))
	defer cleanup()

	cmd := findSubCmd(t, "channels", "dead-letter")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("channels dead-letter with entries: %v", err)
	}
}

func TestCircuitStatusCmd_WithMockServer(t *testing.T) {
	cleanup := setupMockAPI(t, jsonHandler(map[string]any{
		"breakers": []any{
			map[string]any{"provider": "openai", "state": "closed", "failures": float64(0)},
		},
	}))
	defer cleanup()

	cmd := findSubCmd(t, "circuit", "status")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("circuit status: %v", err)
	}
}

func TestModelsListCmd_WithMockServer(t *testing.T) {
	cleanup := setupMockAPI(t, jsonHandler(map[string]any{
		"models": []any{
			map[string]any{"id": "gpt-4", "provider": "openai", "context_window": float64(128000)},
		},
	}))
	defer cleanup()

	cmd := findSubCmd(t, "models", "list")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("models list: %v", err)
	}
}

func TestMCPListCmd_WithMockServer(t *testing.T) {
	cleanup := setupMockAPI(t, jsonHandler(map[string]any{
		"connections": []any{
			map[string]any{"name": "test-server", "status": "connected", "tools_count": float64(5)},
		},
	}))
	defer cleanup()

	cmd := findSubCmd(t, "mcp", "list")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("mcp list: %v", err)
	}
}

func TestMCPListCmd_Empty(t *testing.T) {
	cleanup := setupMockAPI(t, jsonHandler(map[string]any{
		"connections": []any{},
	}))
	defer cleanup()

	cmd := findSubCmd(t, "mcp", "list")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("mcp list empty: %v", err)
	}
}

func TestMemoryWorkingCmd_WithMockServer(t *testing.T) {
	cleanup := setupMockAPI(t, jsonHandler(map[string]any{
		"entries": []any{},
	}))
	defer cleanup()

	cmd := findSubCmd(t, "memory", "working")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("memory working: %v", err)
	}
}

func TestMemoryEpisodicCmd_WithMockServer(t *testing.T) {
	cleanup := setupMockAPI(t, jsonHandler(map[string]any{
		"entries": []any{},
	}))
	defer cleanup()

	cmd := findSubCmd(t, "memory", "episodic")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("memory episodic: %v", err)
	}
}

func TestMemorySemanticCmd_WithMockServer(t *testing.T) {
	cleanup := setupMockAPI(t, jsonHandler(map[string]any{
		"entries": []any{},
	}))
	defer cleanup()

	cmd := findSubCmd(t, "memory", "semantic")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("memory semantic: %v", err)
	}
}

func TestMemorySearchCmd_WithMockServer(t *testing.T) {
	cleanup := setupMockAPI(t, jsonHandler(map[string]any{
		"results": []any{},
	}))
	defer cleanup()

	cmd := findSubCmd(t, "memory", "search")
	if err := cmd.RunE(cmd, []string{"test-query"}); err != nil {
		t.Fatalf("memory search: %v", err)
	}
}

func TestMetricsCostsCmd_WithMockServer(t *testing.T) {
	cleanup := setupMockAPI(t, jsonHandler(map[string]any{
		"total": 0.0,
	}))
	defer cleanup()

	cmd := findSubCmd(t, "metrics", "costs")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("metrics costs: %v", err)
	}
}

func TestMetricsCacheCmd_WithMockServer(t *testing.T) {
	cleanup := setupMockAPI(t, jsonHandler(map[string]any{
		"hits": 0, "misses": 0,
	}))
	defer cleanup()

	cmd := findSubCmd(t, "metrics", "cache")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("metrics cache: %v", err)
	}
}

func TestMetricsCapacityCmd_WithMockServer(t *testing.T) {
	cleanup := setupMockAPI(t, jsonHandler(map[string]any{
		"capacity": "ok",
	}))
	defer cleanup()

	cmd := findSubCmd(t, "metrics", "capacity")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("metrics capacity: %v", err)
	}
}

func TestAdminRosterCmd_WithMockServer(t *testing.T) {
	cleanup := setupMockAPI(t, jsonHandler(map[string]any{
		"agents": []any{},
	}))
	defer cleanup()

	cmd := findSubCmd(t, "admin", "roster")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("admin roster: %v", err)
	}
}

func TestAdminModelsCmd_WithMockServer(t *testing.T) {
	cleanup := setupMockAPI(t, jsonHandler(map[string]any{
		"models": []any{},
	}))
	defer cleanup()

	cmd := findSubCmd(t, "admin", "models")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("admin models: %v", err)
	}
}

func TestAdminSubagentsCmd_WithMockServer(t *testing.T) {
	cleanup := setupMockAPI(t, jsonHandler(map[string]any{
		"subagents": []any{},
	}))
	defer cleanup()

	cmd := findSubCmd(t, "admin", "subagents")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("admin subagents: %v", err)
	}
}

func TestSkillsListCmd_WithMockServer(t *testing.T) {
	cleanup := setupMockAPI(t, jsonHandler(map[string]any{
		"skills": []any{},
	}))
	defer cleanup()

	cmd := findSubCmd(t, "skills", "list")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("skills list: %v", err)
	}
}

func TestSkillsReloadCmd_WithMockServer(t *testing.T) {
	cleanup := setupMockAPI(t, jsonHandler(map[string]any{
		"reloaded": true,
	}))
	defer cleanup()

	cmd := findSubCmd(t, "skills", "reload")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("skills reload: %v", err)
	}
}

func TestSkillsCatalogCmd_WithMockServer(t *testing.T) {
	cleanup := setupMockAPI(t, jsonHandler(map[string]any{
		"catalog": []any{},
	}))
	defer cleanup()

	cmd := findSubCmd(t, "skills", "catalog")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("skills catalog: %v", err)
	}
}

func TestModelsDiagnosticsCmd_WithMockServer(t *testing.T) {
	cleanup := setupMockAPI(t, jsonHandler(map[string]any{
		"routing": "primary",
	}))
	defer cleanup()

	cmd := findSubCmd(t, "models", "diagnostics")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("models diagnostics: %v", err)
	}
}

func TestWalletBalanceCmd_WithLocalStore(t *testing.T) {
	configureAPITestWalletDB(t)

	cmd := findSubCmd(t, "wallet", "balance")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("wallet balance: %v", err)
	}
}

func TestWalletAddressCmd_WithLocalStore(t *testing.T) {
	configureAPITestWalletDB(t)

	cmd := findSubCmd(t, "wallet", "address")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("wallet address: %v", err)
	}
}

func configureAPITestWalletDB(t *testing.T) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "wallet.db")
	old := viper.GetString("database.path")
	viper.Set("database.path", dbPath)
	t.Cleanup(func() {
		restoreAPITestDatabasePath(old)
	})
	store, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open wallet db: %v", err)
	}
	_ = store.Close()
}
