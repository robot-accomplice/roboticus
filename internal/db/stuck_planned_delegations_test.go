package db

import (
	"context"
	"testing"
	"time"
)

// TestRepairStuckPlannedDelegations pins the #20 backlog heal: a delegation outcome left
// 'planned' past the retention is healed to terminal 'failed' with a reason, while an
// in-flight (recent) planned outcome and any already-terminal outcome are left alone.
func TestRepairStuckPlannedDelegations(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()
	old := now.AddDate(0, 0, -3).Format("2006-01-02 15:04:05")
	recent := now.Format("2006-01-02 15:04:05")

	ins := func(id, status, created string) {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO agent_delegation_outcomes (id, parent_task_id, subagent_id, status, created_at) VALUES (?,?,?,?,?)`,
			id, "wf", "sa", status, created); err != nil {
			t.Fatal(err)
		}
	}
	ins("old-planned", "planned", old)
	ins("recent-planned", "planned", recent)
	ins("old-completed", "completed", old)

	n, err := store.repairStuckPlannedDelegations(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("expected 1 stuck-planned healed, got %d", n)
	}
	status := func(id string) string {
		var s string
		_ = store.QueryRowContext(ctx, `SELECT status FROM agent_delegation_outcomes WHERE id=?`, id).Scan(&s)
		return s
	}
	if status("old-planned") != "failed" {
		t.Error("old planned must heal to failed")
	}
	if status("recent-planned") != "planned" {
		t.Error("recent (in-flight) planned must be left alone")
	}
	if status("old-completed") != "completed" {
		t.Error("already-terminal outcome must be untouched")
	}
}
