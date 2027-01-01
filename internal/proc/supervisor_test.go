package proc_test

import (
	"context"
	"errors"
	"net"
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

// A passing health probe must not make a DEAD child look healthy.
//
// This is the foreign-process-on-the-port case, and it is not hypothetical: an orphaned sidecar from
// a previous run, a second tool, or a crashed daemon's leftover child will all answer the probe. The
// probe tests a port and nothing in its answer says who replied, so before the fix runOnce reported
// becameHealthy for a child that had already exited. Run then reset the failure counter, backoffFor(0)
// returned 0, and the supervisor respawned immediately and forever: measured at ~11 restarts/second,
// 847 flap callbacks in three minutes, and a concurrent consumer of the same endpoint starved to zero
// progress, all while the daemon reported the route as live (KOP-149 (#386)).
//
// The capped exponential backoff was correct the whole time; this path simply never reached it. The
// assertion that matters is therefore about RESTART RATE, not about any single callback: with
// liveness gating the probe, failures accumulate and the backoff engages.
func TestSupervisor_ForeignProcessAnsweringTheProbeDoesNotDefeatBackoff(t *testing.T) {
	var probes atomic.Int32
	s := proc.NewSupervisor(helper("brief"), proc.SupervisorConfig{
		// Always passes, as a foreign listener on the managed port would: the probe tests the PORT
		// and nothing in its answer identifies who replied.
		Health:         func(context.Context) error { probes.Add(1); return nil },
		StartupTimeout: 2 * time.Second,
		RestartBackoff: 100 * time.Millisecond,
		MaxBackoff:     2 * time.Second,
		RestartBudget:  3,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	s.Run(ctx)

	// Restart RATE is the property, and it is what was measured in the field: ~11 restarts/second,
	// 847 flap callbacks in three minutes. The cause was not a missing backoff but an unreachable
	// one - every run whose child answered a single probe reported success, Run reset the failure
	// counter, and backoffFor(0) returned 0, so starts came as fast as a process could be forked.
	//
	// With failures accumulating, 100ms doubling permits only a handful of attempts in this window.
	// The bound is deliberately loose: the assertion is "backoff engages", not a precise schedule,
	// so it cannot fail on a slow or loaded machine.
	if got := probes.Load(); got > 12 {
		t.Errorf("%d start attempts in 1.5s: the failure counter is still being reset, so the capped backoff never engages", got)
	}
}

// A port that another process already serves must not get a child (#39). The health probe tests
// the port, so a child started next to a foreign listener looks healthy while it fails to bind; the
// consumer then binds to a server it does not control, and the child's exit makes it flap. Preflight
// is the check before the spawn: while it refuses, no child runs and nothing reports healthy.
func TestSupervisor_PreflightRefusalStartsNoChildAndReportsOnce(t *testing.T) {
	var healthy, reports atomic.Int32
	var last atomic.Value
	s := proc.NewSupervisor(helper("long"), proc.SupervisorConfig{
		Health:         healthyNow,
		Preflight:      func(context.Context) error { return errors.New("port 11435 already serves") },
		RestartBackoff: 20 * time.Millisecond,
		MaxBackoff:     40 * time.Millisecond,
		OnHealthy:      func() { healthy.Add(1) },
		OnStartError:   func(d string) { reports.Add(1); last.Store(d) },
	})
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	s.Run(ctx)

	if n := healthy.Load(); n != 0 {
		t.Errorf("OnHealthy fired %d times while the port was held by another process", n)
	}
	// One report for the whole refusal, not one per retry: the retries run every backoff interval
	// for as long as the conflict lasts, and a report each time is the log flood the issue describes.
	if n := reports.Load(); n != 1 {
		t.Errorf("OnStartError fired %d times; want 1 for one continuous refusal", n)
	}
	if d, _ := last.Load().(string); d != "port 11435 already serves" {
		t.Errorf("diagnostic = %q; want the preflight error", d)
	}
}

// When the conflict ends, the supervisor starts its own child without a restart of the daemon.
func TestSupervisor_StartsTheChildWhenPreflightClears(t *testing.T) {
	var calls atomic.Int32
	s := proc.NewSupervisor(helper("long"), proc.SupervisorConfig{
		Health: healthyNow,
		Preflight: func(context.Context) error {
			if calls.Add(1) <= 2 {
				return errors.New("port held")
			}
			return nil
		},
		RestartBackoff: 10 * time.Millisecond,
		MaxBackoff:     20 * time.Millisecond,
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx)
	waitForState(t, s, proc.StateHealthy, 3*time.Second)
}

// PortFree is the preflight the daemon's sidecars use. It must see a listener that is not the
// supervisor's own child, and pass once that listener is gone.
func TestPortFree_RefusesAHeldPortAndPassesAFreeOne(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	check := proc.PortFree(port)
	if err := check(context.Background()); err == nil {
		t.Fatal("PortFree passed while another listener held the port")
	}
	_ = ln.Close()
	if err := check(context.Background()); err != nil {
		t.Fatalf("PortFree refused a free port: %v", err)
	}
}
