package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"roboticus/internal/mechanic"
	"roboticus/internal/testutil"
)

// TestMechanicRepairTool_RunsSharedRepairRoutine proves the agent self-repair
// tool actually drives the shared mechanic.RunDatabaseRepair routine against the
// live store and surfaces its structured result — not a canned acknowledgement.
// The post-repair integrity check on a healthy temp DB must report "ok", which
// only the real repair path can produce.
func TestMechanicRepairTool_RunsSharedRepairRoutine(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	tool := NewMechanicRepairTool(store, 30, 90, nil)
	if tool.Risk() != RiskDangerous {
		t.Fatalf("mechanic_repair must be RiskDangerous (it writes to the DB), got %v", tool.Risk())
	}

	res, err := tool.Execute(ctx, `{"prune":true}`, nil)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}

	var report mechanic.RepairReport
	if err := json.Unmarshal([]byte(res.Output), &report); err != nil {
		t.Fatalf("output is not a RepairReport: %v\n%s", err, res.Output)
	}
	// The post-repair integrity recheck must have actually run.
	if !strings.EqualFold(report.IntegrityRecheck, "ok") {
		t.Fatalf("expected integrity recheck 'ok' after repair on a healthy DB, got %q", report.IntegrityRecheck)
	}
	// A fresh DB has no dead letters.
	if report.DeadLetters.Count != 0 {
		t.Fatalf("expected no dead letters on a fresh DB, got %d", report.DeadLetters.Count)
	}
}

// TestMechanicRepairTool_NilStoreFailsLoud verifies the tool surfaces a clear
// error rather than silently succeeding when no store is wired.
func TestMechanicRepairTool_NilStoreFailsLoud(t *testing.T) {
	tool := NewMechanicRepairTool(nil, 30, 90, nil)
	if _, err := tool.Execute(context.Background(), `{}`, nil); err == nil {
		t.Fatal("expected error when store is nil")
	}
}
