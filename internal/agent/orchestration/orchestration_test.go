package orchestration

import (
	"testing"
)

// ---------------------------------------------------------------------------
// Orchestrator: creation
// ---------------------------------------------------------------------------

func TestNewOrchestrator(t *testing.T) {
	o := NewOrchestrator()
	if o == nil {
		t.Fatal("NewOrchestrator returned nil")
	}
	if o.workflows == nil {
		t.Fatal("workflows map not initialised")
	}
}

// ---------------------------------------------------------------------------
// Orchestrator: workflow creation
// ---------------------------------------------------------------------------

func TestCreateWorkflow_AssignsIDs(t *testing.T) {
	o := NewOrchestrator()
	tasks := []*Subtask{
		{Description: "first"},
		{Description: "second"},
	}
	wfID := o.CreateWorkflow("test-wf", PatternSequential, tasks)

	if wfID == "" {
		t.Fatal("expected non-empty workflow ID")
	}
	wf := o.GetWorkflow(wfID)
	if wf == nil {
		t.Fatal("GetWorkflow returned nil")
	}
	if wf.Name != "test-wf" {
		t.Errorf("name = %q, want %q", wf.Name, "test-wf")
	}
	if wf.Status != WorkflowCreated {
		t.Errorf("status = %d, want WorkflowCreated", wf.Status)
	}
	// Auto-generated subtask IDs
	for i, st := range wf.Subtasks {
		if st.ID == "" {
			t.Errorf("subtask %d has empty ID", i)
		}
	}
}

func TestCreateWorkflow_PreservesExistingSubtaskIDs(t *testing.T) {
	o := NewOrchestrator()
	tasks := []*Subtask{
		{ID: "custom-id", Description: "explicit"},
		{Description: "auto-id"},
	}
	wfID := o.CreateWorkflow("wf", PatternParallel, tasks)
	wf := o.GetWorkflow(wfID)

	if wf.Subtasks[0].ID != "custom-id" {
		t.Errorf("explicit ID overwritten: got %q", wf.Subtasks[0].ID)
	}
	if wf.Subtasks[1].ID == "" {
		t.Error("auto-generated ID should not be empty")
	}
}

func TestCreateWorkflow_UniqueIDs(t *testing.T) {
	o := NewOrchestrator()
	id1 := o.CreateWorkflow("a", PatternSequential, nil)
	id2 := o.CreateWorkflow("b", PatternSequential, nil)
	if id1 == id2 {
		t.Errorf("workflow IDs should be unique: both %q", id1)
	}
}

// ---------------------------------------------------------------------------
// Orchestrator: GetWorkflow
// ---------------------------------------------------------------------------

func TestGetWorkflow_NotFound(t *testing.T) {
	o := NewOrchestrator()
	if wf := o.GetWorkflow("nonexistent"); wf != nil {
		t.Error("expected nil for unknown workflow")
	}
}

// ---------------------------------------------------------------------------
// Orchestrator: AssignAgent
// ---------------------------------------------------------------------------

func TestAssignAgent_Success(t *testing.T) {
	o := NewOrchestrator()
	wfID := o.CreateWorkflow("wf", PatternSequential, []*Subtask{{Description: "t"}})
	wf := o.GetWorkflow(wfID)
	taskID := wf.Subtasks[0].ID

	if err := o.AssignAgent(wfID, taskID, "agent-1"); err != nil {
		t.Fatalf("AssignAgent: %v", err)
	}
	wf = o.GetWorkflow(wfID)
	if wf.Subtasks[0].AgentID != "agent-1" {
		t.Errorf("AgentID = %q, want %q", wf.Subtasks[0].AgentID, "agent-1")
	}
	if wf.Subtasks[0].Status != SubtaskAssigned {
		t.Errorf("status = %d, want SubtaskAssigned", wf.Subtasks[0].Status)
	}
}

func TestAssignAgent_WorkflowNotFound(t *testing.T) {
	o := NewOrchestrator()
	err := o.AssignAgent("bad-wf", "t1", "a1")
	if err == nil {
		t.Error("expected error for missing workflow")
	}
}

func TestAssignAgent_TaskNotFound(t *testing.T) {
	o := NewOrchestrator()
	wfID := o.CreateWorkflow("wf", PatternSequential, []*Subtask{{Description: "t"}})
	err := o.AssignAgent(wfID, "no-such-task", "a1")
	if err == nil {
		t.Error("expected error for missing task")
	}
}

// ---------------------------------------------------------------------------
// Orchestrator: StartTask
// ---------------------------------------------------------------------------

func TestStartTask_Success(t *testing.T) {
	o := NewOrchestrator()
	wfID := o.CreateWorkflow("wf", PatternSequential, []*Subtask{{Description: "t"}})
	wf := o.GetWorkflow(wfID)
	taskID := wf.Subtasks[0].ID

	if err := o.StartTask(wfID, taskID); err != nil {
		t.Fatalf("StartTask: %v", err)
	}

	wf = o.GetWorkflow(wfID)
	if wf.Status != WorkflowRunning {
		t.Errorf("workflow status = %d, want WorkflowRunning", wf.Status)
	}
	if wf.Subtasks[0].Status != SubtaskRunning {
		t.Errorf("subtask status = %d, want SubtaskRunning", wf.Subtasks[0].Status)
	}
}

func TestStartTask_AlreadyRunningWorkflow(t *testing.T) {
	o := NewOrchestrator()
	wfID := o.CreateWorkflow("wf", PatternParallel, []*Subtask{
		{Description: "a"},
		{Description: "b"},
	})
	wf := o.GetWorkflow(wfID)

	// Start first task -- transitions workflow to Running
	_ = o.StartTask(wfID, wf.Subtasks[0].ID)
	// Start second task -- workflow already Running, should remain Running
	_ = o.StartTask(wfID, wf.Subtasks[1].ID)

	wf = o.GetWorkflow(wfID)
	if wf.Status != WorkflowRunning {
		t.Errorf("workflow status = %d, want WorkflowRunning", wf.Status)
	}
}

func TestStartTask_WorkflowNotFound(t *testing.T) {
	o := NewOrchestrator()
	if err := o.StartTask("bad", "t1"); err == nil {
		t.Error("expected error for missing workflow")
	}
}

func TestStartTask_TaskNotFound(t *testing.T) {
	o := NewOrchestrator()
	wfID := o.CreateWorkflow("wf", PatternSequential, []*Subtask{{Description: "t"}})
	if err := o.StartTask(wfID, "missing"); err == nil {
		t.Error("expected error for missing task")
	}
}

// ---------------------------------------------------------------------------
// Orchestrator: CompleteTask
// ---------------------------------------------------------------------------

func TestCompleteTask_Success(t *testing.T) {
	o := NewOrchestrator()
	wfID := o.CreateWorkflow("wf", PatternSequential, []*Subtask{{Description: "t"}})
	wf := o.GetWorkflow(wfID)
	taskID := wf.Subtasks[0].ID

	if err := o.CompleteTask(wfID, taskID, "done"); err != nil {
		t.Fatalf("CompleteTask: %v", err)
	}

	wf = o.GetWorkflow(wfID)
	if wf.Subtasks[0].Status != SubtaskCompleted {
		t.Errorf("subtask status = %d, want SubtaskCompleted", wf.Subtasks[0].Status)
	}
	if wf.Subtasks[0].Result != "done" {
		t.Errorf("result = %q, want %q", wf.Subtasks[0].Result, "done")
	}
	// Single-task workflow should now be completed
	if wf.Status != WorkflowCompleted {
		t.Errorf("workflow status = %d, want WorkflowCompleted", wf.Status)
	}
}

func TestCompleteTask_WorkflowNotFound(t *testing.T) {
	o := NewOrchestrator()
	if err := o.CompleteTask("bad", "t1", "x"); err == nil {
		t.Error("expected error for missing workflow")
	}
}

func TestCompleteTask_TaskNotFound(t *testing.T) {
	o := NewOrchestrator()
	wfID := o.CreateWorkflow("wf", PatternSequential, []*Subtask{{Description: "t"}})
	if err := o.CompleteTask(wfID, "missing", "x"); err == nil {
		t.Error("expected error for missing task")
	}
}

// ---------------------------------------------------------------------------
// Orchestrator: FailTask
// ---------------------------------------------------------------------------

func TestFailTask_Success(t *testing.T) {
	o := NewOrchestrator()
	wfID := o.CreateWorkflow("wf", PatternSequential, []*Subtask{{Description: "t"}})
	wf := o.GetWorkflow(wfID)
	taskID := wf.Subtasks[0].ID

	if err := o.FailTask(wfID, taskID, "boom"); err != nil {
		t.Fatalf("FailTask: %v", err)
	}

	wf = o.GetWorkflow(wfID)
	if wf.Subtasks[0].Status != SubtaskFailed {
		t.Errorf("subtask status = %d, want SubtaskFailed", wf.Subtasks[0].Status)
	}
	if wf.Subtasks[0].Error != "boom" {
		t.Errorf("error = %q, want %q", wf.Subtasks[0].Error, "boom")
	}
	// Single-task workflow with failure -> WorkflowFailed
	if wf.Status != WorkflowFailed {
		t.Errorf("workflow status = %d, want WorkflowFailed", wf.Status)
	}
}

func TestFailTask_WorkflowNotFound(t *testing.T) {
	o := NewOrchestrator()
	if err := o.FailTask("bad", "t1", "err"); err == nil {
		t.Error("expected error for missing workflow")
	}
}

func TestFailTask_TaskNotFound(t *testing.T) {
	o := NewOrchestrator()
	wfID := o.CreateWorkflow("wf", PatternSequential, []*Subtask{{Description: "t"}})
	if err := o.FailTask(wfID, "missing", "err"); err == nil {
		t.Error("expected error for missing task")
	}
}

// ---------------------------------------------------------------------------
// Orchestrator: checkWorkflowComplete (via CompleteTask/FailTask)
// ---------------------------------------------------------------------------

func TestCheckWorkflowComplete_AllComplete(t *testing.T) {
	o := NewOrchestrator()
	wfID := o.CreateWorkflow("wf", PatternParallel, []*Subtask{
		{Description: "a"},
		{Description: "b"},
	})
	wf := o.GetWorkflow(wfID)
	_ = o.CompleteTask(wfID, wf.Subtasks[0].ID, "r1")
	_ = o.CompleteTask(wfID, wf.Subtasks[1].ID, "r2")

	wf = o.GetWorkflow(wfID)
	if wf.Status != WorkflowCompleted {
		t.Errorf("status = %d, want WorkflowCompleted", wf.Status)
	}
}

func TestCheckWorkflowComplete_MixedCompleteFail(t *testing.T) {
	o := NewOrchestrator()
	wfID := o.CreateWorkflow("wf", PatternParallel, []*Subtask{
		{Description: "a"},
		{Description: "b"},
	})
	wf := o.GetWorkflow(wfID)
	_ = o.CompleteTask(wfID, wf.Subtasks[0].ID, "ok")
	_ = o.FailTask(wfID, wf.Subtasks[1].ID, "bad")

	wf = o.GetWorkflow(wfID)
	if wf.Status != WorkflowFailed {
		t.Errorf("status = %d, want WorkflowFailed (partial failure)", wf.Status)
	}
}

func TestCheckWorkflowComplete_NotAllDone(t *testing.T) {
	o := NewOrchestrator()
	wfID := o.CreateWorkflow("wf", PatternParallel, []*Subtask{
		{Description: "a"},
		{Description: "b"},
	})
	wf := o.GetWorkflow(wfID)
	_ = o.CompleteTask(wfID, wf.Subtasks[0].ID, "ok")
	// Second subtask still pending

	wf = o.GetWorkflow(wfID)
	if wf.Status == WorkflowCompleted || wf.Status == WorkflowFailed {
		t.Errorf("status = %d; should not be terminal with pending tasks", wf.Status)
	}
}
