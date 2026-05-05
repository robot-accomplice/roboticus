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

func TestCronCRUDCmds_DoNotUseCronAPILoopback(t *testing.T) {
	configureCronTestDB(t, func(store *db.Store) {
		_, err := store.ExecContext(t.Context(),
			`INSERT INTO cron_jobs (id, name, enabled, schedule_kind, schedule_expr, agent_id, payload_json)
			 VALUES ('cron-42', 'daily-backup', 1, 'cron', '0 3 * * *', 'default', '{}')`)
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

	if err := cronCreateCmd.RunE(cronCreateCmd, []string{"weekly-review", "0 9 * * 1"}); err != nil {
		t.Fatalf("cron create: %v", err)
	}
	if err := cronDeleteCmd.RunE(cronDeleteCmd, []string{"cron-42"}); err != nil {
		t.Fatalf("cron delete: %v", err)
	}
	if apiCalls != 0 {
		t.Fatalf("cron CRUD commands made %d API call(s), want 0", apiCalls)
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

func TestCronCreateAndDeleteCmd_LocalStore(t *testing.T) {
	configureCronTestDB(t, nil)

	if err := cronCreateCmd.RunE(cronCreateCmd, []string{"daily-backup", "0 3 * * *"}); err != nil {
		t.Fatalf("cron create local store: %v", err)
	}
	data, err := readLocalCronJobs(t.Context())
	if err != nil {
		t.Fatalf("read cron jobs after create: %v", err)
	}
	jobs, _ := data["jobs"].([]any)
	if len(jobs) != 1 {
		t.Fatalf("created cron jobs = %d, want 1", len(jobs))
	}
	job, _ := jobs[0].(map[string]any)
	id, _ := job["id"].(string)
	if id == "" {
		t.Fatalf("created cron job missing id: %#v", job)
	}
	if job["name"] != "daily-backup" || job["schedule_expr"] != "0 3 * * *" {
		t.Fatalf("created cron job mismatch: %#v", job)
	}

	if err := cronDeleteCmd.RunE(cronDeleteCmd, []string{id}); err != nil {
		t.Fatalf("cron delete local store: %v", err)
	}
	data, err = readLocalCronJobs(t.Context())
	if err != nil {
		t.Fatalf("read cron jobs after delete: %v", err)
	}
	jobs, _ = data["jobs"].([]any)
	if len(jobs) != 0 {
		t.Fatalf("cron jobs after delete = %d, want 0", len(jobs))
	}
}

func TestCronAuditDeliveryCmd_LocalStore(t *testing.T) {
	configureCronTestDB(t, func(store *db.Store) {
		_, err := store.ExecContext(t.Context(),
			`INSERT INTO cron_jobs (id, name, enabled, schedule_kind, schedule_expr, agent_id, payload_json, delivery_mode, delivery_channel, delivery_recipient)
			 VALUES
			 ('job-bad-api', 'bad-api', 1, 'cron', '*/5 * * * *', 'default', '{}', 'push', 'api', ''),
			 ('job-good', 'good', 1, 'cron', '*/5 * * * *', 'default', '{}', 'push', 'telegram', 'chat-1')`)
		if err != nil {
			t.Fatalf("insert cron jobs: %v", err)
		}
	})

	data, err := auditLocalCronDelivery(t.Context())
	if err != nil {
		t.Fatalf("audit cron delivery: %v", err)
	}
	jobs, _ := data["jobs"].([]any)
	if len(jobs) != 1 {
		t.Fatalf("affected jobs = %d, want 1", len(jobs))
	}
	job, _ := jobs[0].(map[string]any)
	if job["name"] != "bad-api" {
		t.Fatalf("unexpected affected job: %#v", job)
	}
}

func TestCronRepairDelivery_DisablePush(t *testing.T) {
	configureCronTestDB(t, func(store *db.Store) {
		_, err := store.ExecContext(t.Context(),
			`INSERT INTO cron_jobs (id, name, enabled, schedule_kind, schedule_expr, agent_id, payload_json, delivery_mode, delivery_channel, delivery_recipient)
			 VALUES ('job-bad-api', 'bad-api', 1, 'cron', '*/5 * * * *', 'default', '{}', 'push', 'api', '')`)
		if err != nil {
			t.Fatalf("insert cron job: %v", err)
		}
	})

	data, err := repairLocalCronDelivery(t.Context(), "job-bad-api", "none", "", "")
	if err != nil {
		t.Fatalf("repair cron delivery: %v", err)
	}
	if data["delivery_mode"] != "none" {
		t.Fatalf("repair result = %#v", data)
	}

	jobs, err := readLocalCronJobs(t.Context())
	if err != nil {
		t.Fatalf("read jobs: %v", err)
	}
	rows, _ := jobs["jobs"].([]any)
	job, _ := rows[0].(map[string]any)
	if job["delivery_mode"] != "none" || job["delivery_channel"] != "" || job["delivery_recipient"] != "" {
		t.Fatalf("job not repaired: %#v", job)
	}
}

func TestCronRepairDelivery_AssignsExplicitTarget(t *testing.T) {
	configureCronTestDB(t, func(store *db.Store) {
		_, err := store.ExecContext(t.Context(),
			`INSERT INTO cron_jobs (id, name, enabled, schedule_kind, schedule_expr, agent_id, payload_json, delivery_mode, delivery_channel, delivery_recipient)
			 VALUES ('job-bad-api', 'bad-api', 1, 'cron', '*/5 * * * *', 'default', '{}', 'push', 'api', '')`)
		if err != nil {
			t.Fatalf("insert cron job: %v", err)
		}
	})

	data, err := repairLocalCronDelivery(t.Context(), "job-bad-api", "push", "telegram", "chat-123")
	if err != nil {
		t.Fatalf("repair cron delivery: %v", err)
	}
	if data["delivery_channel"] != "telegram" || data["delivery_recipient"] != "chat-123" {
		t.Fatalf("repair result = %#v", data)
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
