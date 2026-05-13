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
	cleanup := testhelp.SetupForbiddenLoopbackTrap(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiCalls++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer cleanup()

	for _, tt := range []struct {
		name string
		run  func() error
	}{
		{name: "list", run: func() error { return agentsListCmd.RunE(agentsListCmd, nil) }},
		{name: "start", run: func() error { return agentsStartCmd.RunE(agentsStartCmd, []string{"risk_management"}) }},
		{name: "stop", run: func() error { return agentsStopCmd.RunE(agentsStopCmd, []string{"market_analysis"}) }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.run(); err != nil {
				t.Fatalf("%s: %v", tt.name, err)
			}
		})
	}
	if apiCalls != 0 {
		t.Fatalf("agents commands made %d API call(s), want 0", apiCalls)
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

func TestAgentsStartStopCmd_LocalStore(t *testing.T) {
	configureAgentsTestDB(t, seedAgentRows)
	if err := setLocalAgentEnabled(t.Context(), "risk_management", true); err != nil {
		t.Fatalf("start local agent: %v", err)
	}
	if err := setLocalAgentEnabled(t.Context(), "market_analysis", false); err != nil {
		t.Fatalf("stop local agent: %v", err)
	}
	data, err := readLocalAgentRegistry(t.Context())
	if err != nil {
		t.Fatalf("read local agent registry: %v", err)
	}
	agents, _ := data["agents"].([]map[string]any)
	states := map[string]bool{}
	for _, row := range agents {
		if id, _ := row["id"].(string); id != "" {
			enabled, _ := row["enabled"].(bool)
			states[id] = enabled
		}
	}
	if !states["risk_management"] {
		t.Fatalf("risk_management was not enabled: %#v", agents)
	}
	if states["market_analysis"] {
		t.Fatalf("market_analysis was not disabled: %#v", agents)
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
