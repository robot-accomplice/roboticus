package proc_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"roboticus/internal/proc"
)

// healthyNow is a probe that always passes — the child is ready as soon as it's
// spawned (used when the test child is a plain long-lived process).
func healthyNow(context.Context) error { return nil }

func waitForState(t *testing.T, s *proc.Supervisor, want proc.State, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if s.State() == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("state = %s, want %s within %s", s.State(), want, within)
}

func TestSupervisor_BecomesHealthyAndFiresOnHealthy(t *testing.T) {
	var healthyCalls atomic.Int32
	s := proc.NewSupervisor(helper("sleep"), proc.SupervisorConfig{
		Health:    healthyNow,
		OnHealthy: func() { healthyCalls.Add(1) },
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx)

	waitForState(t, s, proc.StateHealthy, 5*time.Second)
	if !s.Healthy() {
		t.Fatal("Healthy() should be true")
	}
	if healthyCalls.Load() < 1 {
		t.Fatal("OnHealthy should have fired at least once")
	}
}

func TestSupervisor_CtxCancelStops(t *testing.T) {
	var unavailable atomic.Int32
	s := proc.NewSupervisor(helper("sleep"), proc.SupervisorConfig{
		Health:        healthyNow,
		OnUnavailable: func() { unavailable.Add(1) },
	})
	ctx, cancel := context.WithCancel(context.Background())
	go s.Run(ctx)
	waitForState(t, s, proc.StateHealthy, 5*time.Second)

	cancel()
	waitForState(t, s, proc.StateStopped, 5*time.Second)
	// Shutdown of a healthy child must signal unavailability so a bound consumer
	// (the embedding client) doesn't keep pointing at the reaped child.
	if unavailable.Load() < 1 {
		t.Fatal("OnUnavailable should fire when a healthy child is stopped via ctx cancel")
	}
}

func TestSupervisor_RestartsOnCrash(t *testing.T) {
	var healthy, unavailable atomic.Int32
	s := proc.NewSupervisor(helper("brief"), proc.SupervisorConfig{
		Health:         healthyNow,
		RestartBackoff: 10 * time.Millisecond, // keep the test fast
		MaxBackoff:     20 * time.Millisecond,
		OnHealthy:      func() { healthy.Add(1) },
		OnUnavailable:  func() { unavailable.Add(1) },
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx)

	// "brief" stays up ~150ms then exits; the supervisor must respawn it, so we
	// see multiple healthy transitions (and unavailable on each crash).
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if healthy.Load() >= 2 && unavailable.Load() >= 1 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("expected restarts: healthy=%d unavailable=%d", healthy.Load(), unavailable.Load())
}

func TestSupervisor_DegradesWhenNeverHealthy(t *testing.T) {
	// Child stays alive but the probe never passes; each spawn fails its startup
	// gate. After RestartBudget consecutive failures the supervisor reports
	// Degraded (and keeps retrying — self-healing — rather than giving up).
	alwaysFailing := func(context.Context) error { return errors.New("not ready") }
	s := proc.NewSupervisor(helper("sleep"), proc.SupervisorConfig{
		Health:         alwaysFailing,
		StartupTimeout: 80 * time.Millisecond,
		HealthInterval: 15 * time.Millisecond,
		RestartBackoff: 5 * time.Millisecond,
		MaxBackoff:     10 * time.Millisecond,
		RestartBudget:  3,
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx)

	waitForState(t, s, proc.StateDegraded, 5*time.Second)
	if s.Healthy() {
		t.Fatal("a never-ready child must not report Healthy")
	}
}

func TestSupervisor_OnStartErrorFiresWhenNeverHealthy(t *testing.T) {
	// A child that never passes its health gate must surface a start error so the
	// failure is diagnosable. OnUnavailable only fires after a process was healthy,
	// so without OnStartError a crash-on-load reports nothing (UI stuck at "starting").
	alwaysFailing := func(context.Context) error { return errors.New("not ready") }
	fired := make(chan string, 8)
	s := proc.NewSupervisor(helper("sleep"), proc.SupervisorConfig{
		Health:         alwaysFailing,
		StartupTimeout: 60 * time.Millisecond,
		HealthInterval: 15 * time.Millisecond,
		RestartBackoff: 5 * time.Millisecond,
		MaxBackoff:     10 * time.Millisecond,
		RestartBudget:  3,
		OnStartError: func(diag string) {
			select {
			case fired <- diag:
			default:
			}
		},
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx)

	select {
	case <-fired:
		// A never-healthy spawn surfaced a start error, as required.
	case <-time.After(5 * time.Second):
		t.Fatal("OnStartError never fired for a child that never became healthy")
	}
}
