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

// TestCloseOrphanedBenchmarks_ClosesAbortedRuns pins the close-out corollary of the
// dedup: a 'running' row left by a crashed/aborted process (older than the staleness
// window) is finalized as 'canceled' so it stops blocking dedup and polluting history,
// while a recent in-flight run and an already-finished run are left untouched.
func TestCloseOrphanedBenchmarks_ClosesAbortedRuns(t *testing.T) {
	store := testTempStore(t)
	ctx := context.Background()

	insert := func(runID, status, startedAt string) {
		t.Helper()
		if err := InsertBaselineRun(ctx, store, BaselineRunRow{
			RunID: runID, Initiator: "test", Status: status, ModelCount: 1,
			Models: []string{"m-" + runID}, Iterations: 1, StartedAt: startedAt,
		}); err != nil {
			t.Fatalf("InsertBaselineRun %s: %v", runID, err)
		}
	}
	insert("live", "running", "")                      // recent, in-flight
	insert("done", "completed", "")                    // finished
	insert("orphan", "running", "2000-01-01 00:00:00") // aborted long ago

	n, err := CloseOrphanedBenchmarks(ctx, store, DefaultBenchmarkStaleAfter)
	if err != nil {
		t.Fatalf("CloseOrphanedBenchmarks: %v", err)
	}
	if n != 1 {
		t.Fatalf("expected exactly 1 orphan closed, got %d", n)
	}

	status := func(runID string) string {
		t.Helper()
		var s string
		if err := store.QueryRowContext(ctx, `SELECT status FROM baseline_runs WHERE run_id=?`, runID).Scan(&s); err != nil {
			t.Fatalf("query %s: %v", runID, err)
		}
		return s
	}
	if got := status("orphan"); got != "canceled" {
		t.Errorf("aborted/orphaned run must be closed as canceled, got %q", got)
	}
	if got := status("live"); got != "running" {
		t.Errorf("a recent in-flight run must NOT be closed out from under itself, got %q", got)
	}
	if got := status("done"); got != "completed" {
		t.Errorf("a finished run must be untouched, got %q", got)
	}
}

// TestCloseDaemonOrphanedBenchmarks pins the daemon-restart close-out: 'api'-initiated
// running rows (the daemon's own, orphaned by restart since the dashboard exercise
// goroutine uses a background context) are closed regardless of age, while a concurrent
// 'cli' run and finished runs are left untouched.
func TestCloseDaemonOrphanedBenchmarks(t *testing.T) {
	store := testTempStore(t)
	ctx := context.Background()

	ins := func(runID, status, initiator string) {
		t.Helper()
		if err := InsertBaselineRun(ctx, store, BaselineRunRow{
			RunID: runID, Initiator: initiator, Status: status, ModelCount: 1,
			Models: []string{"m-" + runID}, Iterations: 1,
		}); err != nil {
			t.Fatalf("InsertBaselineRun %s: %v", runID, err)
		}
	}
	ins("api-orphan", "running", "api") // daemon's own, orphaned by restart
	ins("cli-live", "running", "cli")   // a concurrent CLI run — must survive
	ins("api-done", "completed", "api") // already finished

	n, err := CloseDaemonOrphanedBenchmarks(ctx, store)
	if err != nil {
		t.Fatalf("CloseDaemonOrphanedBenchmarks: %v", err)
	}
	if n != 1 {
		t.Fatalf("expected exactly 1 api orphan closed, got %d", n)
	}

	st := func(id string) string {
		t.Helper()
		var s string
		if err := store.QueryRowContext(ctx, `SELECT status FROM baseline_runs WHERE run_id=?`, id).Scan(&s); err != nil {
			t.Fatalf("query %s: %v", id, err)
		}
		return s
	}
	if got := st("api-orphan"); got != "canceled" {
		t.Errorf("daemon's own orphan must be closed as canceled, got %q", got)
	}
	if got := st("cli-live"); got != "running" {
		t.Errorf("a concurrent CLI run must NOT be closed by daemon startup, got %q", got)
	}
	if got := st("api-done"); got != "completed" {
		t.Errorf("a finished run must be untouched, got %q", got)
	}
}

func TestHasRunningBenchmark_ActiveLongRunningStaleAndCompleted(t *testing.T) {
	store := testTempStore(t)
	ctx := context.Background()

	if HasRunningBenchmark(ctx, store, DefaultBenchmarkStaleAfter) {
		t.Fatal("empty DB must report no running benchmark")
	}

	if err := InsertBaselineRun(ctx, store, BaselineRunRow{
		RunID: "cli-active", Initiator: "cli", Status: "running", ModelCount: 1,
		Models: []string{"bundled-llama.cpp/qwen3.6"}, Iterations: 1,
	}); err != nil {
		t.Fatalf("InsertBaselineRun: %v", err)
	}
	if !HasRunningBenchmark(ctx, store, DefaultBenchmarkStaleAfter) {
		t.Fatal("fresh running benchmark must return true")
	}

	// Age started_at past staleAfter: without recent exercise_results it is treated as abandoned.
	if _, err := store.ExecContext(ctx,
		`UPDATE baseline_runs SET started_at = datetime('now', '-2 hours') WHERE run_id = 'cli-active'`,
	); err != nil {
		t.Fatalf("age started_at: %v", err)
	}
	if HasRunningBenchmark(ctx, store, DefaultBenchmarkStaleAfter) {
		t.Fatal("stale running benchmark with no recent exercise_results must return false")
	}

	// Recording a recent exercise_results row keeps a long (>30m) benchmark run active.
	if _, err := store.ExecContext(ctx,
		`INSERT INTO exercise_results (id, run_id, model, intent_class, complexity, prompt, quality, latency_ms, passed, created_at)
		 VALUES ('er-1', 'cli-active', 'bundled-llama.cpp/qwen3.6', 'CODING', 'complex', 'p', 0.8, 1000, 1, datetime('now'))`,
	); err != nil {
		t.Fatalf("insert exercise_results: %v", err)
	}
	if !HasRunningBenchmark(ctx, store, DefaultBenchmarkStaleAfter) {
		t.Fatal("long running benchmark with recent exercise_results row must return true")
	}

	// Completing the run immediately resumes background inference.
	if err := CompleteBaselineRun(ctx, store, "cli-active", "completed", "", nil, nil); err != nil {
		t.Fatalf("CompleteBaselineRun: %v", err)
	}
	if HasRunningBenchmark(ctx, store, DefaultBenchmarkStaleAfter) {
		t.Fatal("completed benchmark must return false")
	}
}
