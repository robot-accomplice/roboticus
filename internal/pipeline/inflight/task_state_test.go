package inflight

import (
	"testing"
	"time"
)

func TestTaskTracker_Lifecycle(t *testing.T) {
	tt := NewTaskTracker()

	// Create.
	task := tt.Create("t1", "s1", "hello world")
	if task.State != TaskPending {
		t.Fatalf("new task state = %v, want pending", task.State)
	}
	if task.ID != "t1" {
		t.Fatalf("task ID = %v, want t1", task.ID)
	}

	// Start.
	tt.Start("t1", "turn-1")
	got := tt.Get("t1")
	if got.State != TaskRunning {
		t.Fatalf("started task state = %v, want running", got.State)
	}
	if got.TurnID != "turn-1" {
		t.Fatalf("turn ID = %v, want turn-1", got.TurnID)
	}
	if got.StartedAt == nil {
		t.Fatal("started task should have StartedAt")
	}

	// Complete.
	tt.Complete("t1")
	got = tt.Get("t1")
	if got.State != TaskCompleted {
		t.Fatalf("completed task state = %v, want completed", got.State)
	}
	if got.CompletedAt == nil {
		t.Fatal("completed task should have CompletedAt")
	}
}

func TestTaskTracker_Fail(t *testing.T) {
	tt := NewTaskTracker()
	tt.Create("t1", "s1", "content")
	tt.Start("t1", "turn-1")
	tt.Fail("t1", "inference error")

	got := tt.Get("t1")
	if got.State != TaskFailed {
		t.Fatalf("state = %v, want failed", got.State)
	}
	if got.Error != "inference error" {
		t.Fatalf("error = %v", got.Error)
	}
}

func TestTaskTracker_Delegate(t *testing.T) {
	tt := NewTaskTracker()
	tt.Create("t1", "s1", "complex task")
	tt.Delegate("t1", "researcher", []string{"sub-1", "sub-2"})

	got := tt.Get("t1")
	if got.State != TaskDelegated {
		t.Fatalf("state = %v, want delegated", got.State)
	}
	if got.AssignedTo != "researcher" {
		t.Fatalf("assigned to = %v", got.AssignedTo)
	}
	if len(got.Subtasks) != 2 {
		t.Fatalf("subtask count = %d, want 2", len(got.Subtasks))
	}
}

func TestTaskTracker_Classify(t *testing.T) {
	tt := NewTaskTracker()
	tt.Create("t1", "s1", "content")
	tt.Classify("t1", TaskComplex)

	got := tt.Get("t1")
	if got.Classification != TaskComplex {
		t.Fatalf("classification = %v, want complex", got.Classification)
	}
}

func TestTaskTracker_Active(t *testing.T) {
	tt := NewTaskTracker()
	tt.Create("t1", "s1", "a")
	tt.Create("t2", "s1", "b")
	tt.Create("t3", "s1", "c")
	tt.Start("t1", "turn-1")
	tt.Complete("t2")

	active := tt.Active()
	// t1 = running, t3 = pending — both are active. t2 = completed — not active.
	if len(active) != 2 {
		t.Fatalf("active count = %d, want 2", len(active))
	}
}

func TestTaskTracker_Cleanup(t *testing.T) {
	tt := NewTaskTracker()
	tt.Create("t1", "s1", "a")
	tt.Complete("t1")
	// Cheat: set CompletedAt to the past.
	tt.tasks["t1"].CompletedAt = func() *time.Time { t := time.Now().Add(-2 * time.Hour); return &t }()

	removed := tt.Cleanup(1 * time.Hour)
	if removed != 1 {
		t.Fatalf("removed = %d, want 1", removed)
	}
	if tt.Get("t1") != nil {
		t.Fatal("cleaned task should be gone")
	}
}

// Interrupted is a terminal state exactly like completed and failed - an aged-out interrupted
// task must be purged by Cleanup the same as an aged-out completed or failed one. Leaving it
// out of Cleanup's terminal set means every barge-in leaks a Task forever.
func TestTaskTracker_CleanupPurgesInterrupted(t *testing.T) {
	tt := NewTaskTracker()
	tt.Create("t1", "s1", "a")
	tt.Start("t1", "turn-1")
	tt.Interrupt("t1", "barge-in")
	// Cheat: set CompletedAt to the past instead of sleeping.
	tt.tasks["t1"].CompletedAt = func() *time.Time { t := time.Now().Add(-2 * time.Hour); return &t }()

	removed := tt.Cleanup(1 * time.Hour)
	if removed != 1 {
		t.Fatalf("removed = %d, want 1", removed)
	}
	if tt.Get("t1") != nil {
		t.Fatal("aged-out interrupted task should be gone")
	}
}

func TestTaskTracker_GetMissing(t *testing.T) {
	tt := NewTaskTracker()
	if tt.Get("nonexistent") != nil {
		t.Fatal("missing task should return nil")
	}
}

func TestTaskState_String(t *testing.T) {
	tests := []struct {
		state TaskState
		want  string
	}{
		{TaskPending, "pending"},
		{TaskRunning, "running"},
		{TaskCompleted, "completed"},
		{TaskFailed, "failed"},
		{TaskDelegated, "delegated"},
		{TaskState(99), "unknown"},
	}
	for _, tt := range tests {
		if got := tt.state.String(); got != tt.want {
			t.Errorf("TaskState(%d).String() = %q, want %q", tt.state, got, tt.want)
		}
	}
}

// A cancelled turn's task is neither completed nor failed. Recording it as either loses the
// distinction that matters in forensics: whether the work stopped because it finished, because it
// broke, or because something took the turn away from it.
func TestTaskTracker_InterruptIsItsOwnTerminalState(t *testing.T) {
	tt := NewTaskTracker()
	tt.Create("task-1", "sess-1", "do the thing")
	tt.Start("task-1", "turn-1")

	tt.Interrupt("task-1", "barge-in")

	got := tt.Get("task-1")
	if got == nil {
		t.Fatal("task must still be tracked after interruption")
	}
	if got.State != TaskInterrupted {
		t.Errorf("State = %v, want TaskInterrupted", got.State)
	}
	if got.State == TaskCompleted || got.State == TaskFailed {
		t.Error("an interrupted task must not be recorded as completed or failed")
	}
	if got.Error != "barge-in" {
		t.Errorf("Error = %q, want the interruption reason recorded", got.Error)
	}
	if got.CompletedAt == nil {
		t.Error("an interrupted task is terminal and must carry a completion timestamp")
	}
}

func TestTaskState_InterruptedHasAString(t *testing.T) {
	if got := TaskInterrupted.String(); got != "interrupted" {
		t.Errorf("TaskInterrupted.String() = %q, want %q", got, "interrupted")
	}
}

func TestTaskClassification_String(t *testing.T) {
	tests := []struct {
		cls  TaskClassification
		want string
	}{
		{TaskSimple, "simple"},
		{TaskComplex, "complex"},
		{TaskMultiStep, "multi_step"},
		{TaskSpecialist, "specialist"},
		{TaskClassification(99), "unknown"},
	}
	for _, tt := range tests {
		if got := tt.cls.String(); got != tt.want {
			t.Errorf("TaskClassification(%d).String() = %q, want %q", tt.cls, got, tt.want)
		}
	}
}
