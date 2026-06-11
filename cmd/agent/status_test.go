package agent

import (
	"net/http"
	"path/filepath"
	"roboticus/cmd/internal/testhelp"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/statusstate"
	"strings"
	"testing"

	"github.com/spf13/viper"
)

func TestStatusCmd_DoesNotUseStatusAPILoopback(t *testing.T) {
	configureStatusTestDB(t, seedStatusRows)

	apiCalls := 0
	cleanup := testhelp.SetupForbiddenLoopbackTrap(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiCalls++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer cleanup()

	if err := statusCmd.RunE(statusCmd, nil); err != nil {
		t.Fatalf("status: %v", err)
	}
	if apiCalls != 0 {
		t.Fatalf("status made %d API call(s), want 0", apiCalls)
	}
}

func TestStatusCmd_LocalSnapshot(t *testing.T) {
	configureStatusTestDB(t, seedStatusRows)

	snapshot, err := readLocalStatusSnapshot(t.Context())
	if err != nil {
		t.Fatalf("read local status snapshot: %v", err)
	}
	if snapshot.AgentName != "Duncan" {
		t.Fatalf("agent name = %q, want Duncan", snapshot.AgentName)
	}
	if snapshot.SessionsActive != 1 {
		t.Fatalf("active sessions = %d, want 1", snapshot.SessionsActive)
	}
	if snapshot.SkillsEnabled != 1 || snapshot.SkillsTotal != 2 {
		t.Fatalf("skills = %d/%d, want 1/2", snapshot.SkillsEnabled, snapshot.SkillsTotal)
	}
	if snapshot.CronJobs != 2 || snapshot.CronFailed != 1 {
		t.Fatalf("cron = %d/%d failed, want 2/1", snapshot.CronJobs, snapshot.CronFailed)
	}
	if snapshot.CacheHitRatePct != 0 {
		t.Fatalf("cache hit rate = %.1f, want 0 (semantic cache removed in v1.1.1)", snapshot.CacheHitRatePct)
	}
	if snapshot.WalletBalance != 12.5 {
		t.Fatalf("wallet balance = %.2f, want 12.50", snapshot.WalletBalance)
	}
	if !hasStatusProvider(snapshot.Providers, "deepseek", "unknown_local_config_only") {
		t.Fatalf("providers not local-config only: %#v", snapshot.Providers)
	}
	if len(snapshot.Channels) != 1 || snapshot.Channels[0].Status != "configured_enabled" {
		t.Fatalf("channels not config-backed: %#v", snapshot.Channels)
	}
	if err := statusCmd.RunE(statusCmd, nil); err != nil {
		t.Fatalf("status command: %v", err)
	}
}

func TestStatusCmd_UsesSharedOutputGrammar(t *testing.T) {
	configureStatusTestDB(t, seedStatusRows)
	configureAgentHumanOutput(t)

	out := captureAgentStdout(t, func() {
		if err := statusCmd.RunE(statusCmd, nil); err != nil {
			t.Fatalf("status command: %v", err)
		}
	})
	for _, required := range []string{"Agent", "Duncan", "Provider", "State", "Channel", "Status", core.CLIRuleChar} {
		if !strings.Contains(out, required) {
			t.Fatalf("status output missing %q:\n%s", required, out)
		}
	}
}

func hasStatusProvider(providers []statusstate.ProviderStatus, name string, state string) bool {
	for _, provider := range providers {
		if provider.Name == name && provider.State == state {
			return true
		}
	}
	return false
}

func TestStatusCmd_MissingDatabaseStillShowsConfig(t *testing.T) {
	configureStatusTestConfig(t, filepath.Join(t.TempDir(), "missing.db"))

	snapshot, err := readLocalStatusSnapshot(t.Context())
	if err != nil {
		t.Fatalf("read local status snapshot with missing db: %v", err)
	}
	if snapshot.AgentName != "Duncan" || snapshot.Model != "deepseek/deepseek-v4-flash" {
		t.Fatalf("unexpected config snapshot: %#v", snapshot)
	}
	if snapshot.SessionsActive != 0 || snapshot.SkillsTotal != 0 {
		t.Fatalf("missing db should produce zero persisted counts: %#v", snapshot)
	}
}

func configureStatusTestDB(t *testing.T, seed func(*testing.T, *db.Store)) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "status.db")
	configureStatusTestConfig(t, dbPath)

	store, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open status db: %v", err)
	}
	if seed != nil {
		seed(t, store)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close status db: %v", err)
	}
}

func configureStatusTestConfig(t *testing.T, dbPath string) {
	t.Helper()
	oldDB := viper.GetString("database.path")
	oldPort := viper.GetInt("server.port")
	oldAgentNameSet := viper.IsSet("agent.name")
	oldAgentName := viper.GetString("agent.name")
	oldPrimarySet := viper.IsSet("models.primary")
	oldPrimary := viper.GetString("models.primary")
	oldProvidersSet := viper.IsSet("providers")
	oldProviders := viper.GetStringMap("providers")
	oldTelegramSet := viper.IsSet("channels.telegram")
	oldTelegramEnabled := viper.GetBool("channels.telegram.enabled")
	oldTelegramTokenRef := viper.GetString("channels.telegram.token_ref")

	viper.Set("database.path", dbPath)
	viper.Set("server.port", 18789)
	viper.Set("agent.name", "Duncan")
	viper.Set("models.primary", "deepseek/deepseek-v4-flash")
	viper.Set("providers", map[string]any{
		"deepseek": map[string]any{
			"url":    "https://api.deepseek.com",
			"format": "openai",
			"tier":   "cloud",
		},
	})
	viper.Set("channels.telegram.enabled", true)
	viper.Set("channels.telegram.token_ref", "telegram_bot_token")

	t.Cleanup(func() {
		viper.Set("database.path", oldDB)
		viper.Set("server.port", oldPort)
		restoreViperString("agent.name", oldAgentName, oldAgentNameSet)
		restoreViperString("models.primary", oldPrimary, oldPrimarySet)
		if oldProvidersSet {
			viper.Set("providers", oldProviders)
		} else {
			viper.Set("providers", nil)
		}
		if oldTelegramSet {
			viper.Set("channels.telegram.enabled", oldTelegramEnabled)
			viper.Set("channels.telegram.token_ref", oldTelegramTokenRef)
		} else {
			viper.Set("channels.telegram", nil)
		}
	})
}

func configureAgentHumanOutput(t *testing.T) {
	t.Helper()
	oldJSON := viper.GetBool("json")
	oldQuiet := viper.GetBool("quiet")
	oldColor := viper.GetString("color")
	viper.Set("json", false)
	viper.Set("quiet", false)
	viper.Set("color", "never")
	t.Cleanup(func() {
		viper.Set("json", oldJSON)
		viper.Set("quiet", oldQuiet)
		viper.Set("color", oldColor)
	})
}

func seedStatusRows(t *testing.T, store *db.Store) {
	t.Helper()
	statements := []string{
		`INSERT INTO sessions (id, agent_id, scope_key, status, nickname)
		 VALUES ('s-active', 'default', 'test', 'active', 'Duncan')`,
		`INSERT INTO sessions (id, agent_id, scope_key, status, nickname)
		 VALUES ('s-archived', 'default', 'test', 'archived', 'Old')`,
		`INSERT INTO skills (id, name, kind, source_path, content_hash, enabled, version, risk_level)
		 VALUES ('skill-1', 'audit-service', 'instruction', '/tmp/audit.md', 'hash1', 1, '1.0.0', 'Safe')`,
		`INSERT INTO skills (id, name, kind, source_path, content_hash, enabled, version, risk_level)
		 VALUES ('skill-2', 'disabled-skill', 'instruction', '/tmp/disabled.md', 'hash2', 0, '1.0.0', 'Caution')`,
		`INSERT INTO cron_jobs (id, name, enabled, schedule_kind, schedule_expr, agent_id, payload_json, last_status)
		 VALUES ('cron-1', 'healthy cron', 1, 'cron', '* * * * *', 'default', '{}', 'ok')`,
		`INSERT INTO cron_jobs (id, name, enabled, schedule_kind, schedule_expr, agent_id, payload_json, last_status)
		 VALUES ('cron-2', 'failed cron', 1, 'cron', '* * * * *', 'default', '{}', 'failed')`,
		`INSERT INTO inference_costs (id, model, provider, tokens_in, tokens_out, cost, cached)
		 VALUES ('cost-1', 'm1', 'p1', 10, 10, 0.01, 1)`,
		`INSERT INTO inference_costs (id, model, provider, tokens_in, tokens_out, cost, cached)
		 VALUES ('cost-2', 'm1', 'p1', 10, 10, 0.01, 0)`,
		`INSERT INTO wallet_balances (symbol, name, balance, contract, decimals, is_native)
		 VALUES ('USDC', 'USD Coin', 12.5, '0xusdc', 6, 0)`,
	}
	for _, stmt := range statements {
		if _, err := store.ExecContext(t.Context(), stmt); err != nil {
			t.Fatalf("seed status statement failed: %v\n%s", err, stmt)
		}
	}
}
