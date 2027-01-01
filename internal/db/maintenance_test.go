package db

import (
	"context"
	"testing"
	"time"

	"roboticus/internal/core"
)

func TestRunMaintenance_HealthyDB(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()

	rep, err := s.RunMaintenance(ctx, MaintenanceOptions{Prune: true, FullVacuum: true})
	if err != nil {
		t.Fatalf("RunMaintenance: %v", err)
	}
	if !rep.Healthy {
		t.Fatalf("healthy store reported unhealthy: %+v", rep)
	}
	if !rep.FTSRebuilt {
		t.Fatalf("expected fts rebuild on a healthy store, got %+v", rep)
	}
	if !rep.Vacuumed {
		t.Fatalf("expected vacuum to run with FullVacuum, got %+v", rep)
	}
	if rep.PageCount <= 0 || rep.SizeMB <= 0 {
		t.Fatalf("expected non-zero size report, got pages=%d size=%.4f", rep.PageCount, rep.SizeMB)
	}
}

func TestRunMaintenance_IncrementalVacuumIsOnlineSafe(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()

	// Vacuum (not FullVacuum) must use incremental_vacuum — the daemon-routed,
	// online-safe path — and must not error on a healthy DB.
	rep, err := s.RunMaintenance(ctx, MaintenanceOptions{Vacuum: true})
	if err != nil {
		t.Fatalf("RunMaintenance incremental: %v", err)
	}
	if !rep.Vacuumed {
		t.Fatalf("expected incremental vacuum to run, got %+v", rep)
	}
}

// abuse_events is security forensics on a window the operator sets (retention.security_days,
// default 365). A prune repair, which the agent may run on its own, used to delete every row older
// than a hardcoded 30 days before the registry rule ran, so 335 days of forensics went away while
// the config said 365 (KOP-204). This runs the same sequence as the daemon-routed repair.
func TestRunMaintenance_PruneKeepsAbuseEventsInsideSecurityWindow(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC()

	ins := func(id string, age int) {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO abuse_events (id, actor_id, origin, channel, signal_type, severity, action_taken, score, created_at)
			 VALUES (?, 'actor', 'origin', 'chan', 'flood', 'high', 'blocked', 1, ?)`,
			id, now.AddDate(0, 0, -age).Format(dbTimeLayout)); err != nil {
			t.Fatal(err)
		}
	}
	ins("inside-window", core.DefaultSecurityRetentionDays/2)
	ins("past-window", core.DefaultSecurityRetentionDays+30)

	if _, err := store.RunMaintenance(ctx, MaintenanceOptions{Prune: true, Vacuum: true}); err != nil {
		t.Fatalf("maintenance: %v", err)
	}
	if _, err := store.RunHygiene(ctx, RetentionPolicy{SecurityDays: core.DefaultSecurityRetentionDays}, now); err != nil {
		t.Fatalf("hygiene: %v", err)
	}
	assertExactSurvivors(t, store, ctx, "abuse_events", []string{"inside-window"}, []string{"past-window"})
}
