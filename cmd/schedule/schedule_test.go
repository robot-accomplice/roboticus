package schedule

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"roboticus/cmd/internal/testhelp"
	"roboticus/internal/db"
	"testing"

	"github.com/spf13/viper"
)

func TestCronCreateCmd_WithMockServer(t *testing.T) {
	cleanup := testhelp.SetupMockAPI(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("expected POST, got %s", r.Method)
		}
		if r.URL.Path != "/api/cron/jobs" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["name"] != "daily-backup" {
			t.Errorf("unexpected name: %v", body["name"])
		}
		if body["schedule_expr"] != "0 3 * * *" {
			t.Errorf("unexpected schedule: %v", body["schedule_expr"])
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "cron-42"})
	}))
	defer cleanup()

	err := cronCreateCmd.RunE(cronCreateCmd, []string{"daily-backup", "0 3 * * *"})
	if err != nil {
		t.Fatalf("cron create: %v", err)
	}
}

func TestCronDeleteCmd_WithMockServer(t *testing.T) {
	cleanup := testhelp.SetupMockAPI(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete {
			t.Errorf("expected DELETE, got %s", r.Method)
		}
		if r.URL.Path != "/api/cron/jobs/cron-42" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer cleanup()

	err := cronDeleteCmd.RunE(cronDeleteCmd, []string{"cron-42"})
	if err != nil {
		t.Fatalf("cron delete: %v", err)
	}
}

func TestCronRunCmd_WithMockServer(t *testing.T) {
	cleanup := testhelp.SetupMockAPI(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("expected POST, got %s", r.Method)
		}
		if r.URL.Path != "/api/cron/jobs/cron-42/run" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "triggered"})
	}))
	defer cleanup()

	err := cronRunCmd.RunE(cronRunCmd, []string{"cron-42"})
	if err != nil {
		t.Fatalf("cron run: %v", err)
	}
}

func TestCronReadCmds_DoNotUseCronAPILoopback(t *testing.T) {
	configureCronTestDB(t, func(store *db.Store) {
		_, err := store.ExecContext(t.Context(),
			`INSERT INTO cron_jobs (id, name, enabled, schedule_kind, schedule_expr, agent_id, payload_json)
			 VALUES ('job-local', 'local-job', 1, 'cron', '*/5 * * * *', 'default', '{}')`)
		if err != nil {
			t.Fatalf("insert cron job: %v", err)
		}
	})

	apiCalls := 0
	cleanup := testhelp.SetupMockAPI(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiCalls++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer cleanup()

	err := cronListCmd.RunE(cronListCmd, nil)
	if err != nil {
		t.Fatalf("cron list: %v", err)
	}
	err = cronHistoryCmd.RunE(cronHistoryCmd, nil)
	if err != nil {
		t.Fatalf("cron history: %v", err)
	}
	if apiCalls != 0 {
		t.Fatalf("cron read commands made %d API call(s), want 0", apiCalls)
	}
}

func TestCronListCmd_LocalStore(t *testing.T) {
	configureCronTestDB(t, func(store *db.Store) {
		_, err := store.ExecContext(t.Context(),
			`INSERT INTO cron_jobs (id, name, enabled, schedule_kind, schedule_expr, agent_id, payload_json)
			 VALUES
			 ('job-active', 'active-job', 1, 'cron', '*/5 * * * *', 'default', '{}'),
			 ('job-paused', 'paused-job', 0, 'cron', '0 0 * * *', 'default', '{}')`)
		if err != nil {
			t.Fatalf("insert cron jobs: %v", err)
		}
	})

	err := cronListCmd.RunE(cronListCmd, nil)
	if err != nil {
		t.Fatalf("cron list local store: %v", err)
	}
}

func TestCronHistoryCmd_LocalStore(t *testing.T) {
	configureCronTestDB(t, func(store *db.Store) {
		_, err := store.ExecContext(t.Context(),
			`INSERT INTO cron_jobs (id, name, enabled, schedule_kind, schedule_expr, agent_id, payload_json)
			 VALUES ('job-history', 'history-job', 1, 'cron', '0 * * * *', 'default', '{}')`)
		if err != nil {
			t.Fatalf("insert cron job: %v", err)
		}
		_, err = store.ExecContext(t.Context(),
			`INSERT INTO cron_runs (id, job_id, status, duration_ms, error_msg)
			 VALUES ('run-history', 'job-history', 'success', 42, '')`)
		if err != nil {
			t.Fatalf("insert cron run: %v", err)
		}
	})

	err := cronHistoryCmd.RunE(cronHistoryCmd, nil)
	if err != nil {
		t.Fatalf("cron history local store: %v", err)
	}
}

func configureCronTestDB(t *testing.T, seed func(*db.Store)) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "cron.db")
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
		t.Fatalf("open cron db: %v", err)
	}
	if seed != nil {
		seed(store)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close cron db: %v", err)
	}
}
