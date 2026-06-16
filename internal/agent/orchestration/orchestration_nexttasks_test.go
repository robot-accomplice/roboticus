// Code organization: test file split by responsibility (~500-line cap).
package orchestration

import (
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// Orchestrator: NextTasks
// ---------------------------------------------------------------------------

func TestNextTasks_Parallel(t *testing.T) {
	o := NewOrchestrator()
	wfID := o.CreateWorkflow("wf", PatternParallel, []*Subtask{
		{Description: "a"},
		{Description: "b"},
		{Description: "c"},
	})

	ready := o.NextTasks(wfID)
	if len(ready) != 3 {
		t.Errorf("parallel: got %d ready tasks, want 3", len(ready))
	}
}

func TestNextTasks_FanOutFanIn(t *testing.T) {
	o := NewOrchestrator()
	wfID := o.CreateWorkflow("wf", PatternFanOutFanIn, []*Subtask{
		{Description: "a"},
		{Description: "b"},
	})

	ready := o.NextTasks(wfID)
	if len(ready) != 2 {
		t.Errorf("fan-out-fan-in: got %d ready tasks, want 2", len(ready))
	}
}

func TestNextTasks_Sequential(t *testing.T) {
	o := NewOrchestrator()
	wfID := o.CreateWorkflow("wf", PatternSequential, []*Subtask{
		{Description: "first"},
		{Description: "second"},
	})

	ready := o.NextTasks(wfID)
	if len(ready) != 1 {
		t.Fatalf("sequential: got %d ready tasks, want 1", len(ready))
	}
	if ready[0].Description != "first" {
		t.Errorf("first ready task = %q, want %q", ready[0].Description, "first")
	}
}

func TestNextTasks_Handoff(t *testing.T) {
	o := NewOrchestrator()
	wfID := o.CreateWorkflow("wf", PatternHandoff, []*Subtask{
		{Description: "first"},
		{Description: "second"},
	})

	ready := o.NextTasks(wfID)
	if len(ready) != 1 {
		t.Fatalf("handoff: got %d ready tasks, want 1", len(ready))
	}
}

func TestNextTasks_SequentialAfterCompletion(t *testing.T) {
	o := NewOrchestrator()
	wfID := o.CreateWorkflow("wf", PatternSequential, []*Subtask{
		{Description: "first"},
		{Description: "second"},
	})
	wf := o.GetWorkflow(wfID)
	_ = o.CompleteTask(wfID, wf.Subtasks[0].ID, "done")

	ready := o.NextTasks(wfID)
	if len(ready) != 1 {
		t.Fatalf("sequential after complete: got %d, want 1", len(ready))
	}
	if ready[0].Description != "second" {
		t.Errorf("next task = %q, want %q", ready[0].Description, "second")
	}
}

func TestNextTasks_SequentialSkipsFailedToo(t *testing.T) {
	o := NewOrchestrator()
	wfID := o.CreateWorkflow("wf", PatternSequential, []*Subtask{
		{Description: "first"},
		{Description: "second"},
		{Description: "third"},
	})
	wf := o.GetWorkflow(wfID)
	_ = o.FailTask(wfID, wf.Subtasks[0].ID, "err")

	ready := o.NextTasks(wfID)
	if len(ready) != 1 {
		t.Fatalf("got %d, want 1", len(ready))
	}
	if ready[0].Description != "second" {
		t.Errorf("next = %q, want %q", ready[0].Description, "second")
	}
}

func TestNextTasks_SequentialAllDone(t *testing.T) {
	o := NewOrchestrator()
	wfID := o.CreateWorkflow("wf", PatternSequential, []*Subtask{
		{Description: "only"},
	})
	wf := o.GetWorkflow(wfID)
	_ = o.CompleteTask(wfID, wf.Subtasks[0].ID, "done")

	ready := o.NextTasks(wfID)
	if len(ready) != 0 {
		t.Errorf("all done: got %d ready tasks, want 0", len(ready))
	}
}

func TestNextTasks_ParallelExcludesCompleted(t *testing.T) {
	o := NewOrchestrator()
	wfID := o.CreateWorkflow("wf", PatternParallel, []*Subtask{
		{Description: "a"},
		{Description: "b"},
	})
	wf := o.GetWorkflow(wfID)
	_ = o.CompleteTask(wfID, wf.Subtasks[0].ID, "done")

	ready := o.NextTasks(wfID)
	if len(ready) != 1 {
		t.Errorf("parallel after one complete: got %d, want 1", len(ready))
	}
}

func TestNextTasks_WorkflowNotFound(t *testing.T) {
	o := NewOrchestrator()
	if tasks := o.NextTasks("bad"); tasks != nil {
		t.Error("expected nil for missing workflow")
	}
}

// ---------------------------------------------------------------------------
// Orchestrator: MatchCapabilities
// ---------------------------------------------------------------------------

func TestMatchCapabilities_BasicMatch(t *testing.T) {
	o := NewOrchestrator()
	wfID := o.CreateWorkflow("wf", PatternParallel, []*Subtask{
		{Description: "code", Capabilities: []string{"go", "testing"}},
		{Description: "review", Capabilities: []string{"go"}},
		{Description: "deploy", Capabilities: []string{"docker"}},
	})

	matches := o.MatchCapabilities(wfID, []string{"go", "testing"})
	if len(matches) != 2 {
		t.Errorf("got %d matches, want 2", len(matches))
	}
}

func TestMatchCapabilities_NoMatch(t *testing.T) {
	o := NewOrchestrator()
	wfID := o.CreateWorkflow("wf", PatternParallel, []*Subtask{
		{Description: "deploy", Capabilities: []string{"docker"}},
	})

	matches := o.MatchCapabilities(wfID, []string{"python"})
	if len(matches) != 0 {
		t.Errorf("got %d matches, want 0", len(matches))
	}
}

func TestMatchCapabilities_SkipsNonPending(t *testing.T) {
	o := NewOrchestrator()
	wfID := o.CreateWorkflow("wf", PatternParallel, []*Subtask{
		{Description: "a", Capabilities: []string{"go"}},
		{Description: "b", Capabilities: []string{"go"}},
	})
	wf := o.GetWorkflow(wfID)
	_ = o.AssignAgent(wfID, wf.Subtasks[0].ID, "agent-1") // moves to Assigned

	matches := o.MatchCapabilities(wfID, []string{"go"})
	if len(matches) != 1 {
		t.Errorf("got %d matches, want 1 (skip assigned)", len(matches))
	}
}

func TestMatchCapabilities_EmptyCapabilities(t *testing.T) {
	o := NewOrchestrator()
	wfID := o.CreateWorkflow("wf", PatternParallel, []*Subtask{
		{Description: "generic"}, // no required capabilities
	})

	matches := o.MatchCapabilities(wfID, []string{"anything"})
	if len(matches) != 1 {
		t.Errorf("got %d matches, want 1 (task with no requirements)", len(matches))
	}
}

func TestMatchCapabilities_WorkflowNotFound(t *testing.T) {
	o := NewOrchestrator()
	if m := o.MatchCapabilities("bad", []string{"go"}); m != nil {
		t.Error("expected nil for missing workflow")
	}
}

// ---------------------------------------------------------------------------
// Orchestrator: full workflow lifecycle
// ---------------------------------------------------------------------------

func TestWorkflowLifecycle_SequentialEnd2End(t *testing.T) {
	o := NewOrchestrator()
	wfID := o.CreateWorkflow("e2e", PatternSequential, []*Subtask{
		{Description: "step1", Capabilities: []string{"go"}},
		{Description: "step2", Capabilities: []string{"go"}},
	})

	// Step 1
	ready := o.NextTasks(wfID)
	if len(ready) != 1 || ready[0].Description != "step1" {
		t.Fatalf("unexpected first ready task: %+v", ready)
	}
	_ = o.AssignAgent(wfID, ready[0].ID, "a1")
	_ = o.StartTask(wfID, ready[0].ID)
	_ = o.CompleteTask(wfID, ready[0].ID, "result1")

	// Step 2
	ready = o.NextTasks(wfID)
	if len(ready) != 1 || ready[0].Description != "step2" {
		t.Fatalf("unexpected second ready task: %+v", ready)
	}
	_ = o.StartTask(wfID, ready[0].ID)
	_ = o.CompleteTask(wfID, ready[0].ID, "result2")

	wf := o.GetWorkflow(wfID)
	if wf.Status != WorkflowCompleted {
		t.Errorf("final status = %d, want WorkflowCompleted", wf.Status)
	}
}

func TestWorkflowLifecycle_ParallelEnd2End(t *testing.T) {
	o := NewOrchestrator()
	wfID := o.CreateWorkflow("par", PatternParallel, []*Subtask{
		{Description: "a"},
		{Description: "b"},
		{Description: "c"},
	})

	wf := o.GetWorkflow(wfID)
	for _, st := range wf.Subtasks {
		_ = o.StartTask(wfID, st.ID)
	}
	for _, st := range wf.Subtasks {
		_ = o.CompleteTask(wfID, st.ID, "ok")
	}

	wf = o.GetWorkflow(wfID)
	if wf.Status != WorkflowCompleted {
		t.Errorf("status = %d, want WorkflowCompleted", wf.Status)
	}
}

// ---------------------------------------------------------------------------
// Orchestrator: timestamps (#48)
// ---------------------------------------------------------------------------

func TestWorkflow_CreatedAtSet(t *testing.T) {
	o := NewOrchestrator()
	before := time.Now()
	wfID := o.CreateWorkflow("ts", PatternSequential, []*Subtask{{Description: "t"}})
	after := time.Now()

	wf := o.GetWorkflow(wfID)
	if wf.CreatedAt.Before(before) || wf.CreatedAt.After(after) {
		t.Errorf("workflow CreatedAt %v not in [%v, %v]", wf.CreatedAt, before, after)
	}
	if wf.CompletedAt != nil {
		t.Error("workflow CompletedAt should be nil before completion")
	}
}

func TestSubtask_CreatedAtSet(t *testing.T) {
	o := NewOrchestrator()
	before := time.Now()
	wfID := o.CreateWorkflow("ts", PatternSequential, []*Subtask{{Description: "t"}})
	after := time.Now()

	wf := o.GetWorkflow(wfID)
	st := wf.Subtasks[0]
	if st.CreatedAt.Before(before) || st.CreatedAt.After(after) {
		t.Errorf("subtask CreatedAt %v not in [%v, %v]", st.CreatedAt, before, after)
	}
	if st.CompletedAt != nil {
		t.Error("subtask CompletedAt should be nil before completion")
	}
}

func TestSubtask_CompletedAtSetOnComplete(t *testing.T) {
	o := NewOrchestrator()
	wfID := o.CreateWorkflow("ts", PatternSequential, []*Subtask{{Description: "t"}})
	wf := o.GetWorkflow(wfID)

	before := time.Now()
	_ = o.CompleteTask(wfID, wf.Subtasks[0].ID, "done")
	after := time.Now()

	wf = o.GetWorkflow(wfID)
	st := wf.Subtasks[0]
	if st.CompletedAt == nil {
		t.Fatal("subtask CompletedAt should be set after completion")
	}
	if st.CompletedAt.Before(before) || st.CompletedAt.After(after) {
		t.Errorf("subtask CompletedAt %v not in [%v, %v]", *st.CompletedAt, before, after)
	}
}

func TestSubtask_CompletedAtSetOnFail(t *testing.T) {
	o := NewOrchestrator()
	wfID := o.CreateWorkflow("ts", PatternSequential, []*Subtask{{Description: "t"}})
	wf := o.GetWorkflow(wfID)

	_ = o.FailTask(wfID, wf.Subtasks[0].ID, "err")

	wf = o.GetWorkflow(wfID)
	if wf.Subtasks[0].CompletedAt == nil {
		t.Error("subtask CompletedAt should be set after failure")
	}
}

func TestWorkflow_CompletedAtSetOnAllDone(t *testing.T) {
	o := NewOrchestrator()
	wfID := o.CreateWorkflow("ts", PatternSequential, []*Subtask{{Description: "t"}})
	wf := o.GetWorkflow(wfID)

	before := time.Now()
	_ = o.CompleteTask(wfID, wf.Subtasks[0].ID, "done")
	after := time.Now()

	wf = o.GetWorkflow(wfID)
	if wf.CompletedAt == nil {
		t.Fatal("workflow CompletedAt should be set when all done")
	}
	if wf.CompletedAt.Before(before) || wf.CompletedAt.After(after) {
		t.Errorf("workflow CompletedAt %v not in [%v, %v]", *wf.CompletedAt, before, after)
	}
}
