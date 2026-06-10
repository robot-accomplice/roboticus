package schedule

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"roboticus/cmd/internal/testhelp"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"strings"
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
	cleanup := testhelp.SetupForbiddenLoopbackTrap(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiCalls++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer cleanup()

	if err := cronCreateCmd.RunE(cronCreateCmd, []string{"weekly-review", "0 9 * * 1"}); err != nil {
		t.Fatalf("cron create: %v", err)
	}
	if err := cronRunCmd.RunE(cronRunCmd, []string{"daily-backup"}); err != nil {
		t.Fatalf("cron run: %v", err)
	}
	if err := cronRecoverCmd.RunE(cronRecoverCmd, nil); err != nil {
		t.Fatalf("cron recover: %v", err)
	}
	if err := cronDeleteCmd.RunE(cronDeleteCmd, []string{"cron-42"}); err != nil {
		t.Fatalf("cron delete: %v", err)
	}
	if apiCalls != 0 {
		t.Fatalf("cron CRUD commands made %d API call(s), want 0", apiCalls)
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
	cleanup := testhelp.SetupForbiddenLoopbackTrap(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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

func TestCronListCmd_UsesSharedTableGrammar(t *testing.T) {
	configureCronTestDB(t, func(store *db.Store) {
		_, err := store.ExecContext(t.Context(),
			`INSERT INTO cron_jobs (id, name, enabled, schedule_kind, schedule_expr, agent_id, payload_json)
			 VALUES ('job-active', 'active-job', 1, 'cron', '*/5 * * * *', 'default', '{}')`)
		if err != nil {
			t.Fatalf("insert cron job: %v", err)
		}
	})
	restoreOutput := captureScheduleStdout(t)
	configureScheduleHumanOutput(t)

	if err := cronListCmd.RunE(cronListCmd, nil); err != nil {
		t.Fatalf("cron list: %v", err)
	}
	out := restoreOutput()
	for _, required := range []string{"Status", "Name", "Schedule", "Last Run", "Next Run", core.CLIRuleChar, "active-job"} {
		if !strings.Contains(out, required) {
			t.Fatalf("cron list output missing %q:\n%s", required, out)
		}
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

func TestCronRunAndRecoverCmds_LocalStore(t *testing.T) {
	configureCronTestDB(t, func(store *db.Store) {
		_, err := store.ExecContext(t.Context(),
			`INSERT INTO cron_jobs (id, name, enabled, schedule_kind, schedule_expr, agent_id, payload_json, last_status, consecutive_errors, last_error, lease_holder)
			 VALUES
			 ('job-run', 'run-job', 1, 'cron', '*/5 * * * *', 'default', '{}', NULL, 0, NULL, NULL),
			 ('job-failed', 'failed-job', 0, 'cron', '0 * * * *', 'default', '{}', 'error', 3, 'boom', 'stale-worker')`)
		if err != nil {
			t.Fatalf("insert cron jobs: %v", err)
		}
	})

	queued, err := queueLocalCronJobNow(t.Context(), "run-job")
	if err != nil {
		t.Fatalf("queue cron job: %v", err)
	}
	if queued["queued"] != true || queued["name"] != "run-job" {
		t.Fatalf("unexpected queued result: %#v", queued)
	}

	recovered, err := recoverLocalCronJobs(t.Context())
	if err != nil {
		t.Fatalf("recover cron jobs: %v", err)
	}
	if recovered["recovered"] != int64(1) {
		t.Fatalf("recovered = %#v, want 1", recovered)
	}

	jobs, err := readLocalCronJobs(t.Context())
	if err != nil {
		t.Fatalf("read cron jobs: %v", err)
	}
	rows, _ := jobs["jobs"].([]any)
	for _, row := range rows {
		job, _ := row.(map[string]any)
		if job["id"] == "job-failed" && job["enabled"] != true {
			t.Fatalf("failed job not re-enabled: %#v", job)
		}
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

func configureScheduleHumanOutput(t *testing.T) {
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

func captureScheduleStdout(t *testing.T) func() string {
	t.Helper()
	original := os.Stdout
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe stdout: %v", err)
	}
	os.Stdout = writer
	return func() string {
		t.Helper()
		_ = writer.Close()
		os.Stdout = original
		var buf bytes.Buffer
		_, _ = io.Copy(&buf, reader)
		_ = reader.Close()
		return buf.String()
	}
}
