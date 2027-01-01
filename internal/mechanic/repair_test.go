package mechanic

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"roboticus/internal/db"
	"roboticus/internal/testutil"
)

// TestRunDatabaseRepair_HealthyDB proves the shared repair routine executes the
// full pass (maintenance + hygiene + dead-letter summary + integrity recheck)
// and reports a healthy outcome on a fresh database. This is the single routine
// both the CLI mechanic --repair and the agent self-repair tool call, so it must
// fail loud on any step error and surface the post-repair integrity result.
func TestRunDatabaseRepair_HealthyDB(t *testing.T) {
	store := testutil.TempStore(t)

	report, err := RunDatabaseRepair(context.Background(), store, RepairOptions{
		Prune:                   true,
		FullVacuum:              true,
		QuarantineRetentionDays: 30,
	})
	if err != nil {
		t.Fatalf("repair failed: %v", err)
	}
	if !strings.EqualFold(report.IntegrityRecheck, "ok") {
		t.Fatalf("expected integrity recheck 'ok', got %q", report.IntegrityRecheck)
	}
	if !report.Maintenance.Healthy {
		t.Fatalf("expected maintenance to report healthy: %+v", report.Maintenance)
	}
	if report.DeadLetters.Count != 0 {
		t.Fatalf("expected no dead letters on a fresh DB, got %d", report.DeadLetters.Count)
	}
}

// TestRunDatabaseRepair_IncrementalVacuumMode verifies the daemon-resident mode
// (FullVacuum=false) still completes the repair pass without taking a full
// VACUUM — the mode the agent self-repair tool uses against the live store.
func TestRunDatabaseRepair_IncrementalVacuumMode(t *testing.T) {
	store := testutil.TempStore(t)

	report, err := RunDatabaseRepair(context.Background(), store, RepairOptions{
		Prune:                   true,
		FullVacuum:              false,
		QuarantineRetentionDays: 0,
	})
	if err != nil {
		t.Fatalf("repair failed: %v", err)
	}
	if !strings.EqualFold(report.IntegrityRecheck, "ok") {
		t.Fatalf("expected integrity recheck 'ok', got %q", report.IntegrityRecheck)
	}
}

// A dead-lettered outbound write is a write an app promised and the target never accepted. If the
// repair report did not count it, the operator would have no signal that work was silently lost.
func TestRunDatabaseRepair_ReportsOutboundDeadLetters(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	repo := db.NewOutboundWriteRepository(store)
	id, err := repo.Enqueue(ctx, db.OutboundWrite{Target: "tracker", Payload: `{}`, MaxAttempts: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Drain(ctx, time.Now(), 10, func(context.Context, db.OutboundWrite) error { return errors.New("down") }); err != nil {
		t.Fatal(err)
	}

	report, err := RunDatabaseRepair(ctx, store, RepairOptions{})
	if err != nil {
		t.Fatalf("repair failed: %v", err)
	}
	if report.OutboundDeadLetters.Count != 1 || report.OutboundDeadLetters.OldestCreatedAt == "" {
		t.Errorf("outbound dead letters = %+v for dead-lettered write %s, want count 1 with an oldest time", report.OutboundDeadLetters, id)
	}
	if report.DeadLetters.Count != 0 {
		t.Errorf("an outbound dead letter leaked into the delivery count: %d", report.DeadLetters.Count)
	}
}
