package cmd

import (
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

// setupForbiddenLoopbackTrap points the configured server port at an HTTP
// listener that should never be called by first-party CLI commands.
func setupForbiddenLoopbackTrap(t *testing.T) func() {
	t.Helper()
	apiCalls := 0
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiCalls++
		w.WriteHeader(http.StatusInternalServerError)
	})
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
		if apiCalls != 0 {
			t.Fatalf("first-party command made %d forbidden API loopback call(s)", apiCalls)
		}
	}
}

func restoreAPITestDatabasePath(old string) {
	if strings.TrimSpace(old) == "" {
		viper.Set("database.path", core.DefaultConfig().Database.Path)
		return
	}
	viper.Set("database.path", old)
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

func TestCronListCmd_RejectsAPILoopback(t *testing.T) {
	cleanup := setupForbiddenLoopbackTrap(t)
	defer cleanup()

	cmd := findSubCmd(t, "cron", "list")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("cron list: %v", err)
	}
}

func TestCronListCmd_Empty(t *testing.T) {
	cleanup := setupForbiddenLoopbackTrap(t)
	defer cleanup()

	cmd := findSubCmd(t, "cron", "list")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("cron list empty: %v", err)
	}
}

func TestCronHistoryCmd_RejectsAPILoopback(t *testing.T) {
	cleanup := setupForbiddenLoopbackTrap(t)
	defer cleanup()

	cmd := findSubCmd(t, "cron", "history")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("cron history: %v", err)
	}
}

func TestSessionsListCmd_LocalStore(t *testing.T) {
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

func TestChannelsListCmd_RejectsAPILoopback(t *testing.T) {
	cleanup := setupForbiddenLoopbackTrap(t)
	defer cleanup()

	cmd := findSubCmd(t, "channels", "list")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("channels list: %v", err)
	}
}

func TestChannelsDeadLetterCmd_RejectsAPILoopback(t *testing.T) {
	cleanup := setupForbiddenLoopbackTrap(t)
	defer cleanup()

	cmd := findSubCmd(t, "channels", "dead-letter")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("channels dead-letter: %v", err)
	}
}

func TestChannelsDeadLetterCmd_WithEntries(t *testing.T) {
	cleanup := setupForbiddenLoopbackTrap(t)
	defer cleanup()

	cmd := findSubCmd(t, "channels", "dead-letter")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("channels dead-letter with entries: %v", err)
	}
}

func TestModelsListCmd_RejectsAPILoopback(t *testing.T) {
	cleanup := setupForbiddenLoopbackTrap(t)
	defer cleanup()

	cmd := findSubCmd(t, "models", "list")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("models list: %v", err)
	}
}

func TestMCPListCmd_RejectsAPILoopback(t *testing.T) {
	cleanup := setupForbiddenLoopbackTrap(t)
	defer cleanup()

	cmd := findSubCmd(t, "mcp", "list")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("mcp list: %v", err)
	}
}

func TestMCPListCmd_Empty(t *testing.T) {
	cleanup := setupForbiddenLoopbackTrap(t)
	defer cleanup()

	cmd := findSubCmd(t, "mcp", "list")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("mcp list empty: %v", err)
	}
}

func TestMetricsCostsCmd_RejectsAPILoopback(t *testing.T) {
	cleanup := setupForbiddenLoopbackTrap(t)
	defer cleanup()

	cmd := findSubCmd(t, "metrics", "costs")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("metrics costs: %v", err)
	}
}

func TestMetricsCacheCmd_RejectsAPILoopback(t *testing.T) {
	cleanup := setupForbiddenLoopbackTrap(t)
	defer cleanup()

	cmd := findSubCmd(t, "metrics", "cache")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("metrics cache: %v", err)
	}
}

func TestAdminRosterCmd_RejectsAPILoopback(t *testing.T) {
	cleanup := setupForbiddenLoopbackTrap(t)
	defer cleanup()
	ensureAPITestDatabase(t)

	cmd := findSubCmd(t, "admin", "roster")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("admin roster: %v", err)
	}
}

func TestAdminModelsCmd_RejectsAPILoopback(t *testing.T) {
	cleanup := setupForbiddenLoopbackTrap(t)
	defer cleanup()

	cmd := findSubCmd(t, "admin", "models")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("admin models: %v", err)
	}
}

func TestAdminSubagentsCmd_RejectsAPILoopback(t *testing.T) {
	cleanup := setupForbiddenLoopbackTrap(t)
	defer cleanup()
	ensureAPITestDatabase(t)

	cmd := findSubCmd(t, "admin", "subagents")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("admin subagents: %v", err)
	}
}

func ensureAPITestDatabase(t *testing.T) {
	t.Helper()
	store, err := db.Open(viper.GetString("database.path"))
	if err != nil {
		t.Fatalf("open api command test database: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close api command test database: %v", err)
	}
}

func TestSkillsListCmd_RejectsAPILoopback(t *testing.T) {
	cleanup := setupForbiddenLoopbackTrap(t)
	defer cleanup()

	cmd := findSubCmd(t, "skills", "list")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("skills list: %v", err)
	}
}

func TestSkillsReloadCmd_LocalStore(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "skills-reload.db")
	oldDB := viper.GetString("database.path")
	oldSkillsDir := viper.GetString("skills.directory")
	viper.Set("database.path", dbPath)
	viper.Set("skills.directory", filepath.Join(t.TempDir(), "skills"))
	t.Cleanup(func() {
		restoreAPITestDatabasePath(oldDB)
		viper.Set("skills.directory", oldSkillsDir)
	})
	store, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open skills reload db: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close skills reload db: %v", err)
	}

	cmd := findSubCmd(t, "skills", "reload")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("skills reload: %v", err)
	}
}

func TestSkillsCatalogCmd_RejectsAPILoopback(t *testing.T) {
	cleanup := setupForbiddenLoopbackTrap(t)
	defer cleanup()

	cmd := findSubCmd(t, "skills", "catalog")
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatalf("skills catalog: %v", err)
	}
}

func TestModelsDiagnosticsCmd_RejectsAPILoopback(t *testing.T) {
	cleanup := setupForbiddenLoopbackTrap(t)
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
