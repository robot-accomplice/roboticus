package db

import (
	"context"
	"testing"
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
