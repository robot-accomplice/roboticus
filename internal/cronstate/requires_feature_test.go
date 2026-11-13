package cronstate

import (
	"context"
	"testing"
)

// The gate a job was created with must be what the worker later reads. If creation dropped
// RequiresFeature, a job meant to wait for its settings would run on any schedule tick.
func TestCreateJobRecord_StoresRequiresFeature(t *testing.T) {
	store := newValidationStore(t)
	id, err := CreateJobRecord(context.Background(), store, JobCreate{
		Name: "gated", ScheduleKind: "cron", ScheduleExpr: "0 * * * *", AgentID: "duncan",
		PayloadJSON: `{}`, RequiresFeature: "linear_sync",
	})
	if err != nil {
		t.Fatal(err)
	}
	var got *string
	if err := store.QueryRowContext(context.Background(), `SELECT requires_feature FROM cron_jobs WHERE id = ?`, id).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got == nil || *got != "linear_sync" {
		t.Fatalf("requires_feature = %v, want linear_sync", got)
	}

	plain, err := CreateJobRecord(context.Background(), store, JobCreate{
		Name: "plain", ScheduleKind: "cron", ScheduleExpr: "0 * * * *", AgentID: "duncan", PayloadJSON: `{}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	var none *string
	if err := store.QueryRowContext(context.Background(), `SELECT requires_feature FROM cron_jobs WHERE id = ?`, plain).Scan(&none); err != nil {
		t.Fatal(err)
	}
	if none != nil {
		t.Fatalf("ungated job stored requires_feature %q, want NULL", *none)
	}
}
