package cronstate

import (
	"context"
	"errors"
	"testing"
)

// The run policy a job was created with must be what the worker later reads. If creation dropped
// it, an EA briefing would catch up at 15:00 after an outage and an inbox check would run at 03:00.
func TestCreateJobRecord_StoresRunPolicy(t *testing.T) {
	store := newValidationStore(t)
	id, err := CreateJobRecord(context.Background(), store, JobCreate{
		Name: "inbox-check", ScheduleKind: "interval", ScheduleEveryMs: ptrInt64(900000), AgentID: "duncan",
		PayloadJSON: `{}`, LateWindowMs: 1800000, ActiveHours: "TZ=Asia/Dubai 08:00-18:00", Silent: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	var late int64
	var hours string
	var silent bool
	if err := store.QueryRowContext(context.Background(),
		`SELECT late_window_ms, active_hours, silent FROM cron_jobs WHERE id = ?`, id).Scan(&late, &hours, &silent); err != nil {
		t.Fatal(err)
	}
	if late != 1800000 || hours != "TZ=Asia/Dubai 08:00-18:00" || !silent {
		t.Fatalf("stored policy = (%d, %q, %v)", late, hours, silent)
	}
}

// A typo in the window must fail when the job is made, where the author sees it, and not later as
// a job that never runs.
func TestCreateJobRecord_RejectsInvalidRunPolicy(t *testing.T) {
	store := newValidationStore(t)
	for name, in := range map[string]JobCreate{
		"bad window":      {ActiveHours: "nine to five"},
		"negative window": {LateWindowMs: -1},
	} {
		in.Name, in.ScheduleKind, in.ScheduleExpr, in.AgentID, in.PayloadJSON = name, "cron", "0 8 * * *", "duncan", `{}`
		if _, err := CreateJobRecord(context.Background(), store, in); !errors.Is(err, ErrInvalidJob) {
			t.Errorf("%s: err = %v, want ErrInvalidJob", name, err)
		}
	}
}

func ptrInt64(v int64) *int64 { return &v }

// An operator who asks "why did the 08:00 briefing not go out?" reads run history. The skip row
// must carry the policy's reason there, or a skipped run looks the same as a lost one.
func TestReadRuns_ShowsRunPolicyReason(t *testing.T) {
	store := newValidationStore(t)
	ctx := context.Background()
	if _, err := store.ExecContext(ctx,
		`INSERT INTO cron_jobs (id, name, agent_id, schedule_kind, schedule_expr, payload_json, enabled)
		 VALUES ('j1', 'briefing', 'duncan', 'cron', '0 8 * * *', '{}', 1)`); err != nil {
		t.Fatal(err)
	}
	const why = "late_window: scheduled 2026-11-16T08:00:00Z, 7h0m0s late, window 30m0s"
	if _, err := store.ExecContext(ctx,
		`INSERT INTO cron_runs (job_id, status, duration_ms, reason, timestamp)
		 VALUES ('j1', 'skipped_missed', 0, ?, unixepoch('2026-11-16T15:00:00Z') * 1000)`, why); err != nil {
		t.Fatal(err)
	}
	out, err := ReadRunsStrict(ctx, store, 10)
	if err != nil {
		t.Fatal(err)
	}
	runs := out["runs"].([]any)
	if len(runs) != 1 || runs[0].(map[string]any)["reason"] != why {
		t.Fatalf("run history does not show the policy reason: %+v", runs)
	}
}

// A job moved from every 10 minutes to hourly must not fire once more at the old 10-minute slot.
// The worker trusts a stored next_run_at before it reads the expression, so a schedule change must
// clear it; a change that leaves the schedule alone must keep it.
func TestUpdateJobRecord_ScheduleChangeClearsNextRun(t *testing.T) {
	store := newValidationStore(t)
	ctx := context.Background()
	if _, err := store.ExecContext(ctx,
		`INSERT INTO cron_jobs (id, name, agent_id, schedule_kind, schedule_expr, payload_json, enabled, next_run_at)
		 VALUES ('j1', 'watch', 'agent1', 'cron', '*/10 * * * *', '{}', 1, 1765000000000)`); err != nil {
		t.Fatal(err)
	}
	nextRun := func() *int64 {
		var v *int64
		if err := store.QueryRowContext(ctx, `SELECT next_run_at FROM cron_jobs WHERE id = 'j1'`).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	silent := true
	if err := UpdateJobRecord(ctx, store, "j1", JobUpdate{Silent: &silent}); err != nil {
		t.Fatal(err)
	}
	if nextRun() == nil {
		t.Fatal("a change that keeps the schedule must keep next_run_at")
	}
	hourly := "0 * * * *"
	if err := UpdateJobRecord(ctx, store, "j1", JobUpdate{ScheduleExpr: &hourly}); err != nil {
		t.Fatal(err)
	}
	if v := nextRun(); v != nil {
		t.Fatalf("a schedule change must clear next_run_at, got %d", *v)
	}
}
