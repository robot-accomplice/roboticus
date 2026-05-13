package agent

import (
	"net/http"
	"path/filepath"
	"testing"

	"github.com/spf13/viper"

	"roboticus/cmd/internal/testhelp"
	agencycore "roboticus/internal/agency"
	"roboticus/internal/core"
	"roboticus/internal/db"
)

func TestAgencyStatusCmd_DoesNotUseAPILoopback(t *testing.T) {
	configureAgencyTestDB(t, seedAgencyDecision)

	apiCalls := 0
	cleanup := testhelp.SetupForbiddenLoopbackTrap(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiCalls++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer cleanup()

	if err := agencyStatusCmd.RunE(agencyStatusCmd, nil); err != nil {
		t.Fatalf("agency status: %v", err)
	}
	if apiCalls != 0 {
		t.Fatalf("agency status made %d API call(s), want 0", apiCalls)
	}
}

func TestAgencyStatusCmd_LocalSnapshot(t *testing.T) {
	configureAgencyTestDB(t, seedAgencyDecision)

	snapshot, err := readLocalAgencySnapshot(t.Context())
	if err != nil {
		t.Fatalf("read local agency snapshot: %v", err)
	}
	if !snapshot.Enabled {
		t.Fatal("agency should be enabled in test config")
	}
	if snapshot.AgencyLevel != core.AgencyLevelBalanced {
		t.Fatalf("agency level = %q", snapshot.AgencyLevel)
	}
	if snapshot.CloudTokenDailyLimit != 1000 {
		t.Fatalf("cloud token daily limit = %d", snapshot.CloudTokenDailyLimit)
	}
	if snapshot.DispositionCounts[agencycore.DispositionExecuteAllowed] != 1 {
		t.Fatalf("execute_allowed count = %d", snapshot.DispositionCounts[agencycore.DispositionExecuteAllowed])
	}
}

func TestAgencyEvaluateCmd_UsesCentralService(t *testing.T) {
	configureAgencyTestDB(t, seedAgencyEvaluationRows)

	results, err := runLocalAgencyEvaluation(t.Context())
	if err != nil {
		t.Fatalf("run local agency evaluation: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("results = %d, want 1: %#v", len(results), results)
	}
	if results[0].Decision.CandidateID != "scheduler-diagnose-cron-failed" {
		t.Fatalf("candidate id = %q", results[0].Decision.CandidateID)
	}
	if results[0].Outcome != "ready_to_execute" {
		t.Fatalf("outcome = %q", results[0].Outcome)
	}

	snapshot, err := readLocalAgencySnapshot(t.Context())
	if err != nil {
		t.Fatalf("read post-evaluation snapshot: %v", err)
	}
	if snapshot.DispositionCounts[agencycore.DispositionExecuteAllowed] != 1 {
		t.Fatalf("post-evaluation execute_allowed count = %d", snapshot.DispositionCounts[agencycore.DispositionExecuteAllowed])
	}
	if err := agencyEvaluateCmd.RunE(agencyEvaluateCmd, nil); err != nil {
		t.Fatalf("agency evaluate command: %v", err)
	}
}

func configureAgencyTestDB(t *testing.T, seed func(*testing.T, *db.Store)) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "agency.db")
	oldDB := viper.GetString("database.path")
	oldPort := viper.GetInt("server.port")
	oldAgencySet := viper.IsSet("agency")
	oldAgency := viper.GetStringMap("agency")

	viper.Set("database.path", dbPath)
	viper.Set("server.port", 18789)
	viper.Set("agency", map[string]any{
		"enabled":                 true,
		"agency_level":            core.AgencyLevelBalanced,
		"autonomy_level":          core.AutonomyLevelAskForWrites,
		"cadence_minutes":         60,
		"max_concurrent_tasks":    1,
		"cloud_token_daily_limit": 1000,
		"allowed_scopes":          []string{"scheduler", "tasks", "memory"},
		"allowed_action_classes":  []string{"observe", "summarize", "diagnose"},
		"notification_policy":     core.AgencyNotificationSummaryOnly,
	})

	t.Cleanup(func() {
		viper.Set("database.path", oldDB)
		viper.Set("server.port", oldPort)
		if oldAgencySet {
			viper.Set("agency", oldAgency)
		} else {
			viper.Set("agency", nil)
		}
	})

	store, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open agency db: %v", err)
	}
	if seed != nil {
		seed(t, store)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close agency db: %v", err)
	}
}

func seedAgencyDecision(t *testing.T, store *db.Store) {
	t.Helper()
	cfg := core.DefaultConfig().Agency
	cfg.Enabled = true
	cfg.AgencyLevel = core.AgencyLevelBalanced
	if _, err := db.NewAgencyRepository(store).RecordDecision(t.Context(), agencycore.Decision{
		CandidateID: "candidate-1",
		Summary:     "Inspect failed cron job",
		Scope:       "scheduler",
		ActionClass: "diagnose",
		Disposition: agencycore.DispositionExecuteAllowed,
		Reason:      "read-only action is allowed",
	}, cfg, "ready_to_execute"); err != nil {
		t.Fatalf("record agency decision: %v", err)
	}
}

func seedAgencyEvaluationRows(t *testing.T, store *db.Store) {
	t.Helper()
	if _, err := store.ExecContext(t.Context(), `
INSERT INTO cron_jobs (id, name, enabled, schedule_kind, schedule_expr, agent_id, payload_json, last_status, consecutive_errors, next_run_at, last_error)
VALUES ('cron-failed', 'daily security briefing', 1, 'cron', '0 8 * * *', 'agent-1', '{}', 'failed', 2, datetime('now', '+1 hour'), 'provider failed')`); err != nil {
		t.Fatalf("seed agency cron row: %v", err)
	}
}
