// Code organization: test file split by responsibility (~500-line cap).
package orchestration

import (
	"context"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// SubagentManager: additional coverage for gaps
// ---------------------------------------------------------------------------

func TestAgentStatus_String(t *testing.T) {
	tests := []struct {
		status AgentStatus
		want   string
	}{
		{AgentRegistered, "registered"},
		{AgentRunning, "running"},
		{AgentStopped, "stopped"},
		{AgentError, "error"},
		{AgentStatus(99), "unknown"},
	}
	for _, tt := range tests {
		if got := tt.status.String(); got != tt.want {
			t.Errorf("AgentStatus(%d).String() = %q, want %q", tt.status, got, tt.want)
		}
	}
}

func TestSubagentManager_MaxConcurrent(t *testing.T) {
	mgr := NewSubagentManager(5, nil)
	if got := mgr.MaxConcurrent(); got != 5 {
		t.Errorf("MaxConcurrent = %d, want 5", got)
	}
}

func TestSubagentManager_AvailableSlots(t *testing.T) {
	mgr := NewSubagentManager(3, nil)
	if got := mgr.AvailableSlots(); got != 3 {
		t.Errorf("AvailableSlots = %d, want 3", got)
	}

	_ = mgr.Register("a", AgentInstanceConfig{Name: "a"})
	_ = mgr.Start("a")

	if got := mgr.AvailableSlots(); got != 2 {
		t.Errorf("after start: AvailableSlots = %d, want 2", got)
	}
}

func TestSubagentManager_GetAgent_NotFound(t *testing.T) {
	mgr := NewSubagentManager(4, nil)
	_, ok := mgr.GetAgent("nonexistent")
	if ok {
		t.Error("expected ok=false for missing agent")
	}
}

func TestSubagentManager_Start_NotFound(t *testing.T) {
	mgr := NewSubagentManager(4, nil)
	if err := mgr.Start("ghost"); err == nil {
		t.Error("expected error starting unregistered agent")
	}
}

func TestSubagentManager_Stop_NotFound(t *testing.T) {
	mgr := NewSubagentManager(4, nil)
	if err := mgr.Stop("ghost"); err == nil {
		t.Error("expected error stopping unregistered agent")
	}
}

func TestSubagentManager_Stop_NonRunning(t *testing.T) {
	mgr := NewSubagentManager(4, nil)
	_ = mgr.Register("a", AgentInstanceConfig{Name: "a"})
	// Stop without starting -- should still succeed (transitions to Stopped)
	if err := mgr.Stop("a"); err != nil {
		t.Fatalf("Stop non-running agent: %v", err)
	}
	inst, _ := mgr.GetAgent("a")
	if inst.Status != AgentStopped {
		t.Errorf("status = %v, want Stopped", inst.Status)
	}
}

func TestSubagentManager_MarkError_NonRunning(t *testing.T) {
	mgr := NewSubagentManager(4, nil)
	_ = mgr.Register("a", AgentInstanceConfig{Name: "a"})
	// MarkError on a Registered (non-running) agent -- should not panic
	mgr.MarkError("a", "test error")
	inst, _ := mgr.GetAgent("a")
	if inst.Status != AgentError {
		t.Errorf("status = %v, want Error", inst.Status)
	}
}

func TestSubagentManager_MarkError_UnknownAgent(t *testing.T) {
	mgr := NewSubagentManager(4, nil)

	// Marking an agent that does not exist must be a NO-OP, not an invented record. The failure
	// worth catching is the opposite of a panic: a manager that helpfully creates the agent would
	// let a typo'd id become a real subagent with an error state nobody can explain.
	mgr.MarkError("ghost", "no-op")

	if got := mgr.AgentCount(); got != 0 {
		t.Errorf("MarkError on an unknown id produced %d agent(s): a typo'd id became a real subagent", got)
	}
	if _, ok := mgr.GetAgent("ghost"); ok {
		t.Error("MarkError registered the unknown agent it was asked about")
	}
}

func TestSubagentManager_UnregisterRunningAgent(t *testing.T) {
	mgr := NewSubagentManager(4, nil)
	_ = mgr.Register("a", AgentInstanceConfig{Name: "a"})
	_ = mgr.Start("a")

	// Unregistering a running agent should release the slot
	if !mgr.Unregister("a") {
		t.Error("expected Unregister to return true")
	}
	if mgr.AvailableSlots() != 4 {
		t.Errorf("AvailableSlots = %d, want 4 after unregister", mgr.AvailableSlots())
	}
}

func TestSubagentManager_StartWithContext_Cancelled(t *testing.T) {
	mgr := NewSubagentManager(1, nil)
	_ = mgr.Register("a", AgentInstanceConfig{Name: "a"})
	_ = mgr.Start("a") // fills the single slot

	_ = mgr.Register("b", AgentInstanceConfig{Name: "b"})
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancel immediately

	err := mgr.StartWithContext(ctx, "b")
	if err == nil {
		t.Error("expected error for cancelled context")
	}
}

func TestSubagentManager_StartWithContext_NotFound(t *testing.T) {
	mgr := NewSubagentManager(4, nil)
	err := mgr.StartWithContext(context.Background(), "ghost")
	if err == nil {
		t.Error("expected error for unregistered agent")
	}
}

func TestSubagentManager_SlotReleasedOnStop(t *testing.T) {
	mgr := NewSubagentManager(1, nil)
	_ = mgr.Register("a", AgentInstanceConfig{Name: "a"})
	_ = mgr.Start("a")

	if mgr.AvailableSlots() != 0 {
		t.Fatalf("expected 0 available slots")
	}

	_ = mgr.Stop("a")
	if mgr.AvailableSlots() != 1 {
		t.Errorf("AvailableSlots after stop = %d, want 1", mgr.AvailableSlots())
	}

	// Now a second agent should be able to start. A slot is free, so this is the
	// SUCCESS path — give it a generous deadline so slot acquisition / goroutine
	// scheduling on a loaded runner can't flake it. (The short-deadline behavior
	// is exercised by the slot-EXHAUSTION test, which legitimately needs it.)
	_ = mgr.Register("b", AgentInstanceConfig{Name: "b"})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := mgr.StartWithContext(ctx, "b"); err != nil {
		t.Fatalf("Start after slot freed: %v", err)
	}
}
