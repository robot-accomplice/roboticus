// Code organization: smoke test split by responsibility (~500-line cap).
package main

import (
	"context"
	"io"
	"net/http"
	"testing"
)

// TestSmoke_CronLifecycle drives the cron CRUD chain. The created job id is
// reused by the get/delete steps, so they stay in one func to preserve the
// data flow.
func TestSmoke_CronLifecycle(t *testing.T) {
	env := newSmokeEnv(t)
	client, base := env.client, env.base

	// Create.
	resp := post(t, client, base+"/api/cron/jobs", map[string]any{
		"name":          "smoke-test-job",
		"schedule_kind": "cron",
		"schedule_expr": "*/5 * * * *",
		"agent_id":      "default",
		"payload_json":  `{"task":"smoke"}`,
		// A task-bearing job produces user-facing output, so creation-time
		// validation requires a real delivery channel (no silently-dropped report).
		"delivery_mode":      "push",
		"delivery_channel":   "discord",
		"delivery_recipient": "smoke-recipient",
	})
	// 201 Created is correct REST semantics.
	if resp.StatusCode != 200 && resp.StatusCode != 201 {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("status %d — body: %s", resp.StatusCode, string(b))
	}
	body := readJSON(t, resp)
	cronJobID, _ := body["id"].(string)
	t.Logf("PASS: cron job created — id=%v", cronJobID)

	// List.
	resp = get(t, client, base+"/api/cron/jobs")
	assertStatus(t, resp, 200)
	body = readJSON(t, resp)
	jobs, _ := body["jobs"].([]any)
	if len(jobs) == 0 {
		t.Fatal("no cron jobs returned")
	}
	t.Logf("PASS: cron list — count=%d", len(jobs))

	// Get.
	if cronJobID == "" {
		t.Skip("no cron job to get")
	}
	resp = get(t, client, base+"/api/cron/jobs/"+cronJobID)
	assertStatus(t, resp, 200)
	t.Log("PASS: cron get")

	// Delete.
	req, _ := http.NewRequest("DELETE", base+"/api/cron/jobs/"+cronJobID, nil)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	assertStatus(t, resp, 200)
	t.Log("PASS: cron delete")
}

// TestSmoke_SchedulerLease verifies the inline cron lease acquire/contention/
// release model directly against the store.
func TestSmoke_SchedulerLease(t *testing.T) {
	env := newSmokeEnv(t)
	store := env.store

	// Seed a cron job to test lease acquire/release.
	_, err := store.ExecContext(context.Background(),
		`INSERT INTO cron_jobs (id, name, agent_id, schedule_kind, schedule_expr, payload_json, enabled)
		 VALUES ('lease-test', 'lease-test', 'default', 'cron', '* * * * *', '{}', 1)`)
	if err != nil {
		t.Fatalf("seed cron job: %v", err)
	}
	defer func() {
		_, _ = store.ExecContext(context.Background(), `DELETE FROM cron_jobs WHERE id = 'lease-test'`)
	}()

	// Acquire lease — should succeed on the inline columns.
	res, err := store.ExecContext(context.Background(),
		`UPDATE cron_jobs
		 SET lease_holder = 'test-instance', lease_expires_at = (unixepoch('now', '+60 seconds') * 1000)
		 WHERE id = 'lease-test' AND (lease_holder IS NULL OR lease_expires_at < unixepoch('now') * 1000)`)
	if err != nil {
		t.Fatalf("acquire lease: %v", err)
	}
	n, _ := res.RowsAffected()
	if n != 1 {
		t.Fatalf("lease acquire affected %d rows, want 1", n)
	}

	// Second acquire should fail (already held).
	res, err = store.ExecContext(context.Background(),
		`UPDATE cron_jobs
		 SET lease_holder = 'other-instance', lease_expires_at = (unixepoch('now', '+60 seconds') * 1000)
		 WHERE id = 'lease-test' AND (lease_holder IS NULL OR lease_expires_at < unixepoch('now') * 1000)`)
	if err != nil {
		t.Fatalf("second acquire: %v", err)
	}
	n, _ = res.RowsAffected()
	if n != 0 {
		t.Fatalf("second lease acquire affected %d rows, want 0 (already held)", n)
	}

	// Release lease.
	_, err = store.ExecContext(context.Background(),
		`UPDATE cron_jobs SET lease_holder = NULL, lease_expires_at = NULL
		 WHERE id = 'lease-test' AND lease_holder = 'test-instance'`)
	if err != nil {
		t.Fatalf("release lease: %v", err)
	}

	t.Log("PASS: scheduler inline lease — acquire/contention/release all correct")
}
