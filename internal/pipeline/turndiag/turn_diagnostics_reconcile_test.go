package turndiag

import (
	"context"
	"testing"
	"time"

	"roboticus/internal/db"
	"roboticus/internal/testutil"
)

// KOP-209. A turn's total time must reconcile against what was recorded: inference + tool +
// framework stage + residual == total. Before this, framework time was DERIVED as total minus the
// rest, so time no event accounted for was silently called framework latency. These tests pin the
// two halves of that contract: a fully recorded turn leaves no residual, and lost measurement shows
// up AS residual instead of disappearing into a bucket.

func milestone(typ string, atMs, gapMs int64) TurnDiagnosticEvent {
	return TurnDiagnosticEvent{Type: typ, AtMs: atMs, DurationMs: gapMs}
}

func timed(typ string, atMs, durMs int64) TurnDiagnosticEvent {
	return TurnDiagnosticEvent{Type: typ, AtMs: atMs, DurationMs: durMs, timed: true}
}

func TestReconcileTurnTime_FullyRecordedTurnHasNoResidual(t *testing.T) {
	// 0-100 framework, 100-1100 model, 1100-1150 framework, 1150-1450 tool, 1450-1500 framework.
	events := []TurnDiagnosticEvent{
		milestone("model_attempt_started", 100, 100),
		timed("model_attempt_finished", 100, 1000),
		milestone("tool_dispatch_started", 1150, 50),
		timed("tool_call_finished", 1150, 300),
		milestone("response_finalized", 1500, 50),
	}
	got := reconcileTurnTime(events, 1500, 1000)
	if got.ToolMs != 300 || got.FrameworkStageMs != 200 || got.ResidualMs != 0 {
		t.Fatalf("got %+v, want tool=300 framework=200 residual=0", got)
	}
}

// The point of the residual: a tool whose measured duration was lost (recorded as 0) must not make
// its time vanish into "framework latency". It must appear as unexplained time someone can chase.
func TestReconcileTurnTime_LostToolDurationGrowsTheResidual(t *testing.T) {
	events := []TurnDiagnosticEvent{
		milestone("model_attempt_started", 100, 100),
		timed("model_attempt_finished", 100, 1000),
		timed("tool_call_finished", 1400, 0), // the tool really ran 1100-1400
		milestone("response_finalized", 1500, 100),
	}
	got := reconcileTurnTime(events, 1500, 1000)
	if got.ToolMs != 0 || got.FrameworkStageMs != 200 || got.ResidualMs != 300 {
		t.Fatalf("got %+v, want tool=0 framework=200 residual=300", got)
	}
}

// Parallel-safe tools run together. Summing their durations bills the same wall time twice and
// drives the residual negative, which would read as double recording when nothing was wrong.
func TestReconcileTurnTime_ParallelToolsCountWallTimeOnce(t *testing.T) {
	events := []TurnDiagnosticEvent{
		timed("tool_call_finished", 0, 400),
		timed("tool_call_finished", 0, 1000),
		timed("tool_call_finished", 200, 300),
	}
	got := reconcileTurnTime(events, 1000, 0)
	if got.ToolMs != 1000 || got.ResidualMs != 0 {
		t.Fatalf("got %+v, want tool=1000 residual=0", got)
	}
}

// A parallel batch records its results in CALL order, so the last event appended need not be the
// one that ended last. The next milestone must measure from the latest end, or it re-bills tool
// time to the framework.
func TestRecordEvent_GapStartsAtTheLatestEndNotTheLastAppended(t *testing.T) {
	dr := NewTurnDiagnosticsRecorder("s", "t-latest-end", "api")
	now := time.Now()
	// Call 1 started 2s ago and is still the longest; call 2 started 2s ago and took 100ms.
	dr.RecordTimedEvent("tool_call_finished", "ok", "", "", now.Add(-2*time.Second), "", nil)
	dr.mu.Lock()
	dr.events[0].DurationMs = 2000
	dr.events = append(dr.events, TurnDiagnosticEvent{Type: "tool_call_finished", AtMs: dr.events[0].AtMs, DurationMs: 100, timed: true})
	dr.mu.Unlock()
	dr.RecordEvent("parallel_tool_batch", "info", "", "", nil)

	_, events, _ := dr.SnapshotForFlush("ok")
	if gap := events[len(events)-1].DurationMs; gap > 500 {
		t.Fatalf("milestone after a parallel batch claimed %dms; it measured from the shorter call's end", gap)
	}
}

// An abandoned attempt is model time: the provider was working until we stopped asking. Leaving it
// out bills that time elsewhere, and leaving the attempt ACTIVE makes every later snapshot add
// in-flight time for a call that is over.
func TestAbandonedAttempt_CountsAsInferenceAndEndsTheAttempt(t *testing.T) {
	dr := NewTurnDiagnosticsRecorder("s", "t-abandoned", "api")
	// The attempt started 300ms ago. If the abandon left it ACTIVE, the snapshot would add at least
	// another 300ms of in-flight time, so no wait is needed to make that defect visible.
	started := time.Now().Add(-300 * time.Millisecond)
	dr.RecordTimedEvent("model_attempt_started", "info", "", "", started, "", nil)
	dr.RecordTimedEvent("model_attempt_abandoned", "info", "", "", started, "",
		map[string]any{"latency_ms": int64(300)})

	dr.mu.Lock()
	active := dr.activeAttempt
	dr.mu.Unlock()
	if active != nil {
		t.Fatal("an abandoned attempt must end the active attempt")
	}
	summary, _, _ := dr.SnapshotForFlush("ok")
	if summary.TotalInferenceMs != 300 {
		t.Fatalf("total_inference_ms=%d, want exactly the abandoned attempt's 300ms (no in-flight add)", summary.TotalInferenceMs)
	}
}

// The reconciled fields must reach the flushed summary, and they must add up.
func TestSnapshotForFlush_SummaryReconciles(t *testing.T) {
	dr := NewTurnDiagnosticsRecorder("s", "t-sum", "api")
	dr.RecordEvent("model_attempt_started", "info", "", "", nil)
	// The model ran from -80ms to -40ms and the tool from -20ms to now, so the turn has a 20ms gap
	// that belongs to neither. Backdated, so no wait is needed to create it.
	dr.RecordTimedEvent("model_attempt_finished", "ok", "", "", time.Now().Add(-80*time.Millisecond), "",
		map[string]any{"latency_ms": int64(40)})
	dr.RecordTimedEvent("tool_call_finished", "ok", "", "", time.Now().Add(-20*time.Millisecond), "", nil)
	dr.RecordEvent("response_finalized", "ok", "", "", nil)

	s, _, _ := dr.SnapshotForFlush("ok")
	if sum := s.TotalInferenceMs + s.ToolMs + s.FrameworkStageMs + s.ResidualMs; sum != s.TotalMs {
		t.Fatalf("buckets sum to %d, total is %d (%+v)", sum, s.TotalMs, s)
	}
	if s.ToolMs < 15 {
		t.Fatalf("tool_ms=%d, want the ~20ms tool", s.ToolMs)
	}
}

// The reconciliation is only useful if a reader can get it back: it must survive the INSERT
// column/placeholder alignment and migration 200, and the four buckets must still add up to the
// stored total_ms.
func TestStoreTurnDiagnostics_PersistsReconciliation(t *testing.T) {
	store := testutil.TempStore(t)
	sink := Sink{Store: store, FlushTimeout: testFlushTimeout}
	dr := NewTurnDiagnosticsRecorder("sess-1", "turn-reconcile-db", "api")
	dr.RecordTimedEvent("model_attempt_finished", "ok", "", "", time.Now(), "",
		map[string]any{"latency_ms": int64(5)})
	dr.RecordTimedEvent("tool_call_finished", "ok", "", "", time.Now().Add(-30*time.Millisecond), "", nil)
	dr.RecordEvent("response_finalized", "ok", "", "", nil)
	sink.Flush(context.Background(), dr)

	s, err := db.NewRouteQueries(store).ScanTurnDiagnostics(context.Background(), "turn-reconcile-db")
	if err != nil {
		t.Fatalf("read back turn_diagnostics: %v", err)
	}
	if s.ToolMs < 25 {
		t.Errorf("tool_ms=%d, want the ~30ms tool", s.ToolMs)
	}
	if sum := s.TotalInferenceMs + s.ToolMs + s.FrameworkStageMs + s.ResidualMs; sum != s.TotalMs {
		t.Errorf("persisted buckets sum to %d, total_ms is %d (%+v)", sum, s.TotalMs, s)
	}
}

// Regression (2026-12-29): stage_liveness_warning fires while a model attempt is
// in flight. Recording its elapsed gap billed in-flight inference wall time to
// FrameworkStageMs (double-counting ~156s on a 346s turn and driving ResidualMs
// deeply negative). Milestones emitted while activeAttempt != nil must carry 0ms.
func TestRecordEvent_MilestoneDuringActiveAttemptDoesNotBillFramework(t *testing.T) {
	dr := NewTurnDiagnosticsRecorder("s", "t-liveness", "telegram")
	dr.RecordEvent("model_attempt_started", "info", "", "", nil)
	// Simulate 25ms elapsed while inference is in flight.
	time.Sleep(25 * time.Millisecond)
	dr.RecordEvent("stage_liveness_warning", "warn", "", "", nil)

	dr.mu.Lock()
	warnDur := dr.events[len(dr.events)-1].DurationMs
	dr.mu.Unlock()
	if warnDur != 0 {
		t.Fatalf("milestone emitted during active inference billed %dms to framework, want 0", warnDur)
	}
}
