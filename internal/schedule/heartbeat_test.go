package schedule

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"kopos/internal/core"
)

// TestDrainPendingTick pins the single-flight primitive: an overlap tick buffered
// while a pass ran to completion is removed (so the next pass waits for the next real
// interval instead of firing back-to-back), and draining an empty channel never
// blocks. This is what stops a heartbeat pass that outruns its interval from thrashing
// a single-slot local host.
func TestDrainPendingTick(t *testing.T) {
	c := make(chan time.Time, 1)
	c <- time.Now() // a tick that fired while the previous pass was still running
	drainPendingTick(c)
	if len(c) != 0 {
		t.Fatalf("drainPendingTick left %d buffered ticks, want 0 (overlap not dropped)", len(c))
	}

	// Non-blocking no-op when nothing is pending (the pass finished within its interval).
	done := make(chan struct{})
	go func() { drainPendingTick(c); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("drainPendingTick blocked on an empty channel")
	}
}

// mockTask implements HeartbeatTask for testing.
type mockTask struct {
	kind      HeartbeatTaskKind
	callCount atomic.Int32
	result    TaskResult
}

func (m *mockTask) Kind() HeartbeatTaskKind { return m.kind }
func (m *mockTask) Run(_ context.Context, _ *TickContext) TaskResult {
	m.callCount.Add(1)
	return m.result
}

func TestNewHeartbeatDaemon(t *testing.T) {
	task := &mockTask{kind: TaskMemoryPrune, result: TaskResult{Success: true}}
	d := NewHeartbeatDaemon(30*time.Second, []HeartbeatTask{task})
	if d.interval != 30*time.Second {
		t.Fatalf("expected 30s, got %v", d.interval)
	}
	if d.originalInterval != 30*time.Second {
		t.Fatalf("expected originalInterval 30s, got %v", d.originalInterval)
	}
	if len(d.tasks) != 1 {
		t.Fatalf("expected 1 task, got %d", len(d.tasks))
	}
}

func TestHeartbeatDaemon_AdjustInterval(t *testing.T) {
	tests := []struct {
		name     string
		base     time.Duration
		tier     core.SurvivalTier
		expected time.Duration
	}{
		{"thriving keeps base", 30 * time.Second, core.SurvivalTierThriving, 30 * time.Second},
		{"growth keeps base", 30 * time.Second, core.SurvivalTierGrowth, 30 * time.Second},
		{"stable keeps base", 30 * time.Second, core.SurvivalTierStable, 30 * time.Second},
		{"survival doubles", 30 * time.Second, core.SurvivalTierSurvival, 60 * time.Second},
		{"dead 10x", 30 * time.Second, core.SurvivalTierDead, 5 * time.Minute},
		{"clamp min", 3 * time.Second, core.SurvivalTierThriving, 10 * time.Second},
		{"clamp max normal", 10 * time.Minute, core.SurvivalTierThriving, 5 * time.Minute},
		{"dead allows up to 1h", 10 * time.Minute, core.SurvivalTierDead, 1 * time.Hour},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := NewHeartbeatDaemon(tt.base, nil)
			d.adjustInterval(tt.tier)
			if d.interval != tt.expected {
				t.Fatalf("expected %v, got %v", tt.expected, d.interval)
			}
		})
	}
}

func TestHeartbeatDaemon_RunCancelledImmediately(t *testing.T) {
	task := &mockTask{kind: TaskCacheEvict, result: TaskResult{Success: true}}
	d := NewHeartbeatDaemon(10*time.Second, []HeartbeatTask{task})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	done := make(chan struct{})
	go func() {
		d.Run(ctx, func() *TickContext {
			return &TickContext{SurvivalTier: core.SurvivalTierStable, Timestamp: time.Now()}
		})
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
}

func TestHeartbeatDaemon_TasksExecuted(t *testing.T) {
	task := &mockTask{kind: TaskMetricSnapshot, result: TaskResult{Success: true}}
	d := NewHeartbeatDaemon(20*time.Millisecond, []HeartbeatTask{task})

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	d.Run(ctx, func() *TickContext {
		return &TickContext{SurvivalTier: core.SurvivalTierStable, Timestamp: time.Now()}
	})

	count := task.callCount.Load()
	if count == 0 {
		t.Fatal("expected task to be called at least once")
	}
}

func TestHeartbeatDaemon_WakeTrigger(t *testing.T) {
	task := &mockTask{
		kind:   TaskSurvivalCheck,
		result: TaskResult{Success: true, ShouldWake: true},
	}
	d := NewHeartbeatDaemon(20*time.Millisecond, []HeartbeatTask{task})

	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()

	d.Run(ctx, func() *TickContext {
		return &TickContext{SurvivalTier: core.SurvivalTierStable, Timestamp: time.Now()}
	})

	// ShouldWake causes an immediate re-run, so call count should be > number of ticks.
	count := task.callCount.Load()
	if count < 2 {
		t.Fatalf("expected wake to cause extra runs, got %d calls", count)
	}
}

func TestHeartbeatTaskKind_Constants(t *testing.T) {
	kinds := []HeartbeatTaskKind{
		TaskSurvivalCheck, TaskUSDCMonitor, TaskMemoryPrune,
		TaskCacheEvict, TaskMetricSnapshot, TaskAgentCardRefresh,
	}
	seen := make(map[HeartbeatTaskKind]bool)
	for _, k := range kinds {
		if seen[k] {
			t.Fatalf("duplicate kind: %s", k)
		}
		seen[k] = true
		if k == "" {
			t.Fatal("empty kind constant")
		}
	}
}

// --- Wave 11: #102 Heartbeat distributed loops ---

func TestDefaultDomainIntervals(t *testing.T) {
	di := DefaultDomainIntervals()
	if di.Financial <= 0 || di.Memory <= 0 || di.Monitoring <= 0 || di.Default <= 0 {
		t.Error("all domain intervals should be positive")
	}
}

func TestDomainForTask(t *testing.T) {
	tests := []struct {
		kind   HeartbeatTaskKind
		domain string
	}{
		{TaskSurvivalCheck, "financial"},
		{TaskUSDCMonitor, "financial"},
		{TaskMemoryPrune, "memory"},
		{TaskCacheEvict, "memory"},
		{TaskMetricSnapshot, "monitoring"},
		{TaskAgentCardRefresh, "monitoring"},
		{"custom_task", "default"},
	}
	for _, tc := range tests {
		got := domainForTask(tc.kind)
		if got != tc.domain {
			t.Errorf("domainForTask(%q) = %q, want %q", tc.kind, got, tc.domain)
		}
	}
}

func TestDomainIntervals_IntervalForDomain(t *testing.T) {
	di := DomainIntervals{
		Financial:  10 * time.Second,
		Memory:     20 * time.Second,
		Monitoring: 30 * time.Second,
		Default:    40 * time.Second,
	}
	if di.intervalForDomain("financial") != 10*time.Second {
		t.Error("financial interval mismatch")
	}
	if di.intervalForDomain("memory") != 20*time.Second {
		t.Error("memory interval mismatch")
	}
	if di.intervalForDomain("monitoring") != 30*time.Second {
		t.Error("monitoring interval mismatch")
	}
	if di.intervalForDomain("unknown") != 40*time.Second {
		t.Error("unknown should fall back to default")
	}
}

func TestRunDistributed_CancelledImmediately(t *testing.T) {
	task1 := &mockTask{kind: TaskSurvivalCheck, result: TaskResult{Success: true}}
	task2 := &mockTask{kind: TaskMemoryPrune, result: TaskResult{Success: true}}
	d := NewHeartbeatDaemon(30*time.Second, []HeartbeatTask{task1, task2})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	done := make(chan struct{})
	go func() {
		d.RunDistributed(ctx, DefaultDomainIntervals(), func() *TickContext {
			return &TickContext{SurvivalTier: core.SurvivalTierStable, Timestamp: time.Now()}
		})
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("RunDistributed did not return after cancel")
	}
}

func TestRunDistributed_TasksExecuted(t *testing.T) {
	financialTask := &mockTask{kind: TaskUSDCMonitor, result: TaskResult{Success: true}}
	memoryTask := &mockTask{kind: TaskCacheEvict, result: TaskResult{Success: true}}

	d := NewHeartbeatDaemon(20*time.Millisecond, []HeartbeatTask{financialTask, memoryTask})

	intervals := DomainIntervals{
		Financial:  20 * time.Millisecond,
		Memory:     20 * time.Millisecond,
		Monitoring: 20 * time.Millisecond,
		Default:    20 * time.Millisecond,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	d.RunDistributed(ctx, intervals, func() *TickContext {
		return &TickContext{SurvivalTier: core.SurvivalTierStable, Timestamp: time.Now()}
	})

	if financialTask.callCount.Load() == 0 {
		t.Error("financial task should have been called")
	}
	if memoryTask.callCount.Load() == 0 {
		t.Error("memory task should have been called")
	}
}

func TestTickContext_Fields(t *testing.T) {
	tc := &TickContext{
		CreditBalance: 100.5,
		USDCBalance:   50.0,
		SurvivalTier:  core.SurvivalTierGrowth,
		Timestamp:     time.Now(),
	}
	if tc.CreditBalance != 100.5 {
		t.Fatal("CreditBalance mismatch")
	}
	if tc.SurvivalTier != core.SurvivalTierGrowth {
		t.Fatal("SurvivalTier mismatch")
	}
}

func TestRunDistributed_SurvivalTierBackoffIsPerDomainAndRaceFree(t *testing.T) {
	financialTask := &mockTask{kind: TaskUSDCMonitor, result: TaskResult{Success: true}}
	memoryTask := &mockTask{kind: TaskCacheEvict, result: TaskResult{Success: true}}
	d := NewHeartbeatDaemon(20*time.Millisecond, []HeartbeatTask{financialTask, memoryTask})

	intervals := DomainIntervals{
		Financial:  20 * time.Millisecond,
		Memory:     20 * time.Millisecond,
		Monitoring: 20 * time.Millisecond,
		Default:    20 * time.Millisecond,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()

	// Dead tier triggers backoff (clamped to >=10s) after the first tick on each domain,
	// so neither domain should tick repeatedly inside 150ms, and running concurrently
	// across 2 domains must be race-free under -race.
	d.RunDistributed(ctx, intervals, func() *TickContext {
		return &TickContext{SurvivalTier: core.SurvivalTierDead, Timestamp: time.Now()}
	})

	if got := financialTask.callCount.Load(); got != 1 {
		t.Fatalf("financial task ticks under Dead backoff = %d, want 1", got)
	}
	if got := memoryTask.callCount.Load(); got != 1 {
		t.Fatalf("memory task ticks under Dead backoff = %d, want 1", got)
	}
}
