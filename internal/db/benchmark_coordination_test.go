package db

import (
	"context"
	"testing"
)

// TestRunningBenchmarks_CrossProcessDedup pins the shared-DB signal the UI and CLI
// use to see each other's in-flight benchmarks and refuse duplicates: only a recent
// 'running' baseline_run counts; completed runs and stale (crashed) 'running' rows
// are excluded.
func TestRunningBenchmarks_CrossProcessDedup(t *testing.T) {
	store := testTempStore(t)
	ctx := context.Background()

	insert := func(runID, status, model, startedAt string) {
		t.Helper()
		if err := InsertBaselineRun(ctx, store, BaselineRunRow{
			RunID:      runID,
			Initiator:  "test",
			Status:     status,
			ModelCount: 1,
			Models:     []string{model},
			Iterations: 1,
			StartedAt:  startedAt, // "" -> datetime('now'); an explicit old value forces staleness
		}); err != nil {
			t.Fatalf("InsertBaselineRun %s: %v", runID, err)
		}
	}
	insert("run-live", "running", "model-a", "")                     // recent, in-flight
	insert("run-done", "completed", "model-b", "")                   // finished
	insert("run-stale", "running", "model-c", "2000-01-01 00:00:00") // crashed long ago

	got, err := RunningBenchmarks(ctx, store, DefaultBenchmarkStaleAfter)
	if err != nil {
		t.Fatalf("RunningBenchmarks: %v", err)
	}
	if rb, ok := got["model-a"]; !ok {
		t.Error("a recent running benchmark (model-a) must be detected for cross-process dedup")
	} else if rb.RunID != "run-live" || rb.Initiator != "test" {
		t.Errorf("running benchmark metadata missing: %+v", rb)
	}
	if _, ok := got["model-b"]; ok {
		t.Error("a completed run (model-b) must NOT be reported as running")
	}
	if _, ok := got["model-c"]; ok {
		t.Error("a stale (crashed) running row (model-c) must be excluded so it doesn't block forever")
	}
}
