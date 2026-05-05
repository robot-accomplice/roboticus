package admin

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"roboticus/cmd/internal/testhelp"
	"roboticus/internal/db"
	"strings"
	"testing"

	"github.com/spf13/viper"
)

func TestAdminStatsCmd_DoesNotUseStatsAPILoopback(t *testing.T) {
	callCount := 0
	cleanup := testhelp.SetupMockAPI(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"unexpected api call"}`))
	}))
	defer cleanup()

	withMetricsStore(t, func(store *db.Store) {
		if _, err := store.ExecContext(context.Background(), `
INSERT INTO inference_costs (id, model, provider, tokens_in, tokens_out, cost, cached, latency_ms)
VALUES ('c1', 'deepseek-v4-flash', 'deepseek', 100, 25, 0.01, 0, 1200)`); err != nil {
			t.Fatalf("seed inference_costs: %v", err)
		}
	})

	_ = captureAdminStdout(t, func() {
		if err := adminStatsCmd.RunE(adminStatsCmd, nil); err != nil {
			t.Fatalf("admin stats local readers: %v", err)
		}
	})
	if callCount != 0 {
		t.Fatalf("admin stats must not call stats API loopback; got %d call(s)", callCount)
	}
}

func TestAdminModelsCmd_DoesNotUseModelsAvailableAPILoopback(t *testing.T) {
	source, err := os.ReadFile("admin.go")
	if err != nil {
		t.Fatalf("read admin.go: %v", err)
	}
	if strings.Contains(string(source), "/api/models/available") {
		t.Fatalf("admin models must not call /api/models/available")
	}
}

func TestAdminModelsCmd_LocalConfigInventory(t *testing.T) {
	withAdminModelsConfig(t)

	out := captureAdminStdout(t, func() {
		if err := adminModelsCmd.RunE(adminModelsCmd, nil); err != nil {
			t.Fatalf("admin models local inventory: %v", err)
		}
	})

	for _, want := range []string{
		`"name": "deepseek"`,
		`"health_state": "unknown"`,
		`"evidence": "local_config_only"`,
		`"primary": "deepseek/deepseek-v4-flash"`,
		`"ollama/gemma4"`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
}

func TestAdminRosterSubagentsCmds_DoNotUseAgentInventoryAPILoopback(t *testing.T) {
	withAdminAgentStore(t, seedAdminAgentRows)

	callCount := 0
	cleanup := testhelp.SetupMockAPI(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"unexpected api call"}`))
	}))
	defer cleanup()

	for _, tc := range []struct {
		name string
		cmd  func() error
	}{
		{"roster", func() error { return adminRosterCmd.RunE(adminRosterCmd, nil) }},
		{"subagents", func() error { return adminSubagentsCmd.RunE(adminSubagentsCmd, nil) }},
	} {
		if err := tc.cmd(); err != nil {
			t.Fatalf("admin %s local registry: %v", tc.name, err)
		}
	}
	if callCount != 0 {
		t.Fatalf("admin roster/subagents must not call agent inventory API loopback; got %d call(s)", callCount)
	}

	source, err := os.ReadFile("admin.go")
	if err != nil {
		t.Fatalf("read admin.go: %v", err)
	}
	for _, banned := range []string{`/api/roster`, `/api/subagents`} {
		if strings.Contains(string(source), banned) {
			t.Fatalf("admin inventory retained API loopback marker %q", banned)
		}
	}
}

func TestAdminRosterAndSubagentsCmd_LocalStore(t *testing.T) {
	withAdminAgentStore(t, seedAdminAgentRows)

	rosterOut := captureAdminStdout(t, func() {
		if err := adminRosterCmd.RunE(adminRosterCmd, nil); err != nil {
			t.Fatalf("admin roster local store: %v", err)
		}
	})
	for _, want := range []string{
		`"evidence": "local_agent_registry"`,
		`"role": "orchestrator"`,
		`"role": "subagent"`,
		`"source_role": "specialist"`,
		`"shared_skills": [`,
		`"audit-service"`,
	} {
		if !strings.Contains(rosterOut, want) {
			t.Fatalf("admin roster output missing %q:\n%s", want, rosterOut)
		}
	}

	subagentsOut := captureAdminStdout(t, func() {
		if err := adminSubagentsCmd.RunE(adminSubagentsCmd, nil); err != nil {
			t.Fatalf("admin subagents local store: %v", err)
		}
	})
	if strings.Contains(subagentsOut, `"role": "orchestrator"`) {
		t.Fatalf("admin subagents should not include orchestrator:\n%s", subagentsOut)
	}
	for _, want := range []string{
		`"count": 2`,
		`"id": "market_analysis"`,
		`"id": "risk_management"`,
		`"supervisor": "duncan"`,
	} {
		if !strings.Contains(subagentsOut, want) {
			t.Fatalf("admin subagents output missing %q:\n%s", want, subagentsOut)
		}
	}
}

func TestMetricsDBBackedCmds_DoNotUseStatsAPILoopback(t *testing.T) {
	source, err := os.ReadFile("metrics.go")
	if err != nil {
		t.Fatalf("read metrics.go: %v", err)
	}
	src := string(source)
	for _, banned := range []string{
		`APIGet("/api/stats/costs"`,
		`APIGet("/api/stats/cache"`,
		`APIGet("/api/stats/transactions`,
	} {
		if strings.Contains(src, banned) {
			t.Fatalf("db-backed metrics retained API loopback marker %q", banned)
		}
	}
	if !strings.Contains(src, `APIGet("/api/stats/capacity"`) {
		t.Fatalf("capacity should remain an explicit live daemon/API path until daemon-control seam exists")
	}
}

func TestAdminStatsCmd_LocalStore(t *testing.T) {
	withMetricsStore(t, func(store *db.Store) {
		if _, err := store.ExecContext(context.Background(), `
INSERT INTO semantic_cache (id, prompt_hash, response, model)
VALUES ('sc1', 'h1', 'cached response', 'deepseek-v4-flash')`); err != nil {
			t.Fatalf("seed semantic_cache: %v", err)
		}
		if _, err := store.ExecContext(context.Background(), `
INSERT INTO inference_costs (id, model, provider, tokens_in, tokens_out, cost, cached, latency_ms, quality_score)
VALUES ('c1', 'deepseek-v4-flash', 'deepseek', 100, 25, 0.01, 1, 1200, 0.9)`); err != nil {
			t.Fatalf("seed inference_costs: %v", err)
		}
	})

	out := captureAdminStdout(t, func() {
		if err := adminStatsCmd.RunE(adminStatsCmd, nil); err != nil {
			t.Fatalf("admin stats local store: %v", err)
		}
	})
	for _, want := range []string{
		"--- Costs ---",
		"--- Cache ---",
		"--- Efficiency ---",
		`"model": "deepseek-v4-flash"`,
		`"cached_entries": 1`,
		`"requests": 1`,
		`"most_expensive_model": "deepseek/deepseek-v4-flash"`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("admin stats output missing %q:\n%s", want, out)
		}
	}
}

func TestMetricsCostsCmd_LocalStore(t *testing.T) {
	withMetricsStore(t, func(store *db.Store) {
		if _, err := store.ExecContext(context.Background(), `
INSERT INTO inference_costs (id, model, provider, tokens_in, tokens_out, cost, cached, latency_ms)
VALUES ('c1', 'deepseek-v4-flash', 'deepseek', 100, 25, 0.01, 0, 1200)`); err != nil {
			t.Fatalf("seed inference_costs: %v", err)
		}
	})

	out := captureAdminStdout(t, func() {
		if err := metricsCostsCmd.RunE(metricsCostsCmd, nil); err != nil {
			t.Fatalf("metrics costs local store: %v", err)
		}
	})
	if !strings.Contains(out, `"model": "deepseek-v4-flash"`) || !strings.Contains(out, `"cost_source": "estimated"`) {
		t.Fatalf("cost output missing seeded row:\n%s", out)
	}
}

func TestMetricsCacheCmd_LocalStore(t *testing.T) {
	withMetricsStore(t, func(store *db.Store) {
		if _, err := store.ExecContext(context.Background(), `
INSERT INTO semantic_cache (id, prompt_hash, response, model)
VALUES ('sc1', 'h1', 'cached response', 'deepseek-v4-flash')`); err != nil {
			t.Fatalf("seed semantic_cache: %v", err)
		}
		if _, err := store.ExecContext(context.Background(), `
INSERT INTO inference_costs (id, model, provider, tokens_in, tokens_out, cost, cached, latency_ms)
VALUES ('c1', 'deepseek-v4-flash', 'deepseek', 100, 25, 0.01, 1, 1200)`); err != nil {
			t.Fatalf("seed cached inference: %v", err)
		}
	})

	out := captureAdminStdout(t, func() {
		if err := metricsCacheCmd.RunE(metricsCacheCmd, nil); err != nil {
			t.Fatalf("metrics cache local store: %v", err)
		}
	})
	if !strings.Contains(out, `"cached_entries": 1`) || !strings.Contains(out, `"hit_rate": 1`) {
		t.Fatalf("cache output missing local stats:\n%s", out)
	}
}

func TestMetricsTransactionsCmd_LocalStore(t *testing.T) {
	withMetricsStore(t, func(store *db.Store) {
		if _, err := store.ExecContext(context.Background(), `
INSERT INTO transactions (id, tx_type, amount, currency, counterparty, tx_hash)
VALUES ('tx1', 'credit', 10.5, 'USDC', 'operator', '0xabc')`); err != nil {
			t.Fatalf("seed transactions: %v", err)
		}
	})

	out := captureAdminStdout(t, func() {
		if err := metricsTransactionsCmd.RunE(metricsTransactionsCmd, nil); err != nil {
			t.Fatalf("metrics transactions local store: %v", err)
		}
	})
	if !strings.Contains(out, `"tx_type": "credit"`) || !strings.Contains(out, `"tx_hash": "0xabc"`) {
		t.Fatalf("transaction output missing seeded row:\n%s", out)
	}
}

func withAdminModelsConfig(t *testing.T) {
	t.Helper()
	oldPrimary := viper.GetString("models.primary")
	oldFallbacks := viper.GetStringSlice("models.fallbacks")
	oldProvidersFile := viper.GetString("providers_file")
	oldDB := viper.GetString("database.path")
	oldPort := viper.GetInt("server.port")
	viper.Set("models.primary", "deepseek/deepseek-v4-flash")
	viper.Set("models.fallbacks", []string{"ollama/gemma4"})
	viper.Set("providers_file", filepath.Join(t.TempDir(), "providers.toml"))
	viper.Set("database.path", filepath.Join(t.TempDir(), "state.db"))
	viper.Set("server.port", 18789)
	t.Cleanup(func() {
		viper.Set("models.primary", oldPrimary)
		viper.Set("models.fallbacks", oldFallbacks)
		viper.Set("providers_file", oldProvidersFile)
		viper.Set("database.path", oldDB)
		viper.Set("server.port", oldPort)
	})
}

func withMetricsStore(t *testing.T, seed func(*db.Store)) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "stats.db")
	store, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open stats db: %v", err)
	}
	seed(store)
	if err := store.Close(); err != nil {
		t.Fatalf("close stats db: %v", err)
	}

	oldDB := viper.GetString("database.path")
	oldPrimary := viper.GetString("models.primary")
	oldProvidersFile := viper.GetString("providers_file")
	oldPort := viper.GetInt("server.port")
	viper.Set("database.path", dbPath)
	viper.Set("models.primary", "deepseek/deepseek-v4-flash")
	viper.Set("providers_file", filepath.Join(t.TempDir(), "providers.toml"))
	viper.Set("server.port", 18789)
	t.Cleanup(func() {
		viper.Set("database.path", oldDB)
		viper.Set("models.primary", oldPrimary)
		viper.Set("providers_file", oldProvidersFile)
		viper.Set("server.port", oldPort)
	})
}

func withAdminAgentStore(t *testing.T, seed func(*testing.T, *db.Store)) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "agents.db")
	store, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open admin agents db: %v", err)
	}
	if seed != nil {
		seed(t, store)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close admin agents db: %v", err)
	}

	oldDB := viper.GetString("database.path")
	oldProvidersFile := viper.GetString("providers_file")
	oldAgentIDSet := viper.IsSet("agent.id")
	oldAgentID := viper.GetString("agent.id")
	oldAgentNameSet := viper.IsSet("agent.name")
	oldAgentName := viper.GetString("agent.name")
	oldPrimarySet := viper.IsSet("models.primary")
	oldPrimary := viper.GetString("models.primary")
	oldPort := viper.GetInt("server.port")
	viper.Set("database.path", dbPath)
	viper.Set("providers_file", filepath.Join(t.TempDir(), "providers.toml"))
	viper.Set("agent.id", "default")
	viper.Set("agent.name", "Duncan")
	viper.Set("models.primary", "deepseek/deepseek-v4-flash")
	viper.Set("server.port", 18789)
	t.Cleanup(func() {
		viper.Set("database.path", oldDB)
		viper.Set("providers_file", oldProvidersFile)
		restoreViperString("agent.id", oldAgentID, oldAgentIDSet)
		restoreViperString("agent.name", oldAgentName, oldAgentNameSet)
		restoreViperString("models.primary", oldPrimary, oldPrimarySet)
		viper.Set("server.port", oldPort)
	})
}

func restoreViperString(key string, value string, wasSet bool) {
	if wasSet {
		viper.Set(key, value)
		return
	}
	viper.Set(key, nil)
}

func seedAdminAgentRows(t *testing.T, store *db.Store) {
	t.Helper()
	statements := []string{
		`INSERT INTO skills (id, name, kind, source_path, content_hash, enabled)
		 VALUES ('skill-1', 'audit-service', 'structured', '/tmp/audit-service/SKILL.md', 'hash-1', 1)`,
		`INSERT INTO sub_agents (id, name, display_name, model, role, description, skills_json, enabled, session_count, status)
		 VALUES ('sa1', 'market_analysis', 'Market Analysis', 'auto', 'specialist', 'Analyze markets', '["market-analysis"]', 1, 5, 'registered')`,
		`INSERT INTO sub_agents (id, name, display_name, model, role, description, skills_json, enabled, session_count, status)
		 VALUES ('sa2', 'risk_management', 'Risk Management', 'auto', 'worker', 'Manage risk', '["risk-management"]', 0, 2, 'stopped')`,
	}
	for _, stmt := range statements {
		if _, err := store.ExecContext(t.Context(), stmt); err != nil {
			t.Fatalf("seed admin agent statement failed: %v\n%s", err, stmt)
		}
	}
}

func captureAdminStdout(t *testing.T, fn func()) string {
	t.Helper()
	original := os.Stdout
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe stdout: %v", err)
	}
	os.Stdout = write
	var buf bytes.Buffer
	done := make(chan struct{})
	go func() {
		_, _ = buf.ReadFrom(read)
		close(done)
	}()
	fn()
	_ = write.Close()
	os.Stdout = original
	<-done
	return buf.String()
}
