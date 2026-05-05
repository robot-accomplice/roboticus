package agent

import (
	"net/http"
	"path/filepath"
	"roboticus/cmd/internal/testhelp"
	"roboticus/internal/db"
	"testing"

	"github.com/spf13/viper"
)

func TestAgentsListCmd_DoesNotUseAgentsAPILoopback(t *testing.T) {
	configureAgentsTestDB(t, seedAgentRows)

	apiCalls := 0
	cleanup := testhelp.SetupMockAPI(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiCalls++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer cleanup()

	if err := agentsListCmd.RunE(agentsListCmd, nil); err != nil {
		t.Fatalf("agents list: %v", err)
	}
	if apiCalls != 0 {
		t.Fatalf("agents list made %d API call(s), want 0", apiCalls)
	}
}

func TestAgentsListCmd_LocalStore(t *testing.T) {
	configureAgentsTestDB(t, seedAgentRows)

	data, err := readLocalAgentRegistry(t.Context())
	if err != nil {
		t.Fatalf("read local agent registry: %v", err)
	}
	agents, _ := data["agents"].([]map[string]any)
	if len(agents) != 3 {
		t.Fatalf("expected primary agent plus 2 subagents, got %d: %#v", len(agents), agents)
	}
	if agents[0]["role"] != "orchestrator" {
		t.Fatalf("first agent should be orchestrator, got %#v", agents[0])
	}
	foundSubagent := false
	for _, row := range agents {
		if row["id"] == "market_analysis" {
			foundSubagent = true
			if row["role"] != "subagent" {
				t.Fatalf("subagent role was not normalized: %#v", row)
			}
			if row["source_role"] != "specialist" {
				t.Fatalf("source role not preserved: %#v", row)
			}
		}
	}
	if !foundSubagent {
		t.Fatalf("expected market_analysis in registry: %#v", agents)
	}
	if err := agentsListCmd.RunE(agentsListCmd, nil); err != nil {
		t.Fatalf("agents list command: %v", err)
	}
}

func configureAgentsTestDB(t *testing.T, seed func(*testing.T, *db.Store)) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "agents.db")
	oldDB := viper.GetString("database.path")
	oldPort := viper.GetInt("server.port")
	oldAgentIDSet := viper.IsSet("agent.id")
	oldAgentID := viper.GetString("agent.id")
	oldAgentNameSet := viper.IsSet("agent.name")
	oldAgentName := viper.GetString("agent.name")
	oldPrimarySet := viper.IsSet("models.primary")
	oldPrimary := viper.GetString("models.primary")
	viper.Set("database.path", dbPath)
	viper.Set("server.port", 18789)
	viper.Set("agent.id", "default")
	viper.Set("agent.name", "Duncan")
	viper.Set("models.primary", "deepseek/deepseek-v4-flash")
	t.Cleanup(func() {
		viper.Set("database.path", oldDB)
		viper.Set("server.port", oldPort)
		restoreViperString("agent.id", oldAgentID, oldAgentIDSet)
		restoreViperString("agent.name", oldAgentName, oldAgentNameSet)
		restoreViperString("models.primary", oldPrimary, oldPrimarySet)
	})

	store, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open agents db: %v", err)
	}
	if seed != nil {
		seed(t, store)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close agents db: %v", err)
	}
}

func restoreViperString(key string, value string, wasSet bool) {
	if wasSet {
		viper.Set(key, value)
		return
	}
	viper.Set(key, nil)
}

func seedAgentRows(t *testing.T, store *db.Store) {
	t.Helper()
	statements := []string{
		`INSERT INTO sub_agents (id, name, display_name, model, role, description, skills_json, enabled, session_count, status)
		 VALUES ('sa1', 'market_analysis', 'Market Analysis', 'auto', 'specialist', 'Analyze markets', '["market-analysis"]', 1, 5, 'registered')`,
		`INSERT INTO sub_agents (id, name, display_name, model, role, description, skills_json, enabled, session_count, status)
		 VALUES ('sa2', 'risk_management', 'Risk Management', 'auto', 'worker', 'Manage risk', '["risk-management"]', 0, 2, 'stopped')`,
	}
	for _, stmt := range statements {
		if _, err := store.ExecContext(t.Context(), stmt); err != nil {
			t.Fatalf("seed agents statement failed: %v\n%s", err, stmt)
		}
	}
}
