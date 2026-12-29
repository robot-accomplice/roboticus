// Code organization: part of package pipeline, split by responsibility to honor the ~500-line cap.
package turndiag

import (
	"testing"
	"time"
)

// The obvious question -- "where did this turn's non-model time go?" -- must be answerable with the
// obvious query. Milestone events recorded DurationMs=0, so grouping by event_type returned nothing
// for every framework stage and the cost was recoverable only by differencing at_ms across rows.
// Not knowing that trick is why an investigation into framework spend (2026-08-08) first concluded
// the data was missing when it was merely unsurfaced.
func TestRecordEvent_MilestoneCarriesItsOwnStageCost(t *testing.T) {
	dr := NewTurnDiagnosticsRecorder("s", "t-stage-cost", "api")

	dr.RecordEvent("task_synthesis_completed", "ok", "", "", nil)
	time.Sleep(25 * time.Millisecond)
	dr.RecordEvent("context_pressure_assessed", "ok", "", "", nil)

	_, events, ok := dr.SnapshotForFlush("ok")
	if !ok {
		t.Fatal("SnapshotForFlush returned ok=false")
	}
	if len(events) < 2 {
		t.Fatalf("want 2 events, got %d", len(events))
	}
	if events[1].DurationMs < 20 {
		t.Errorf("the second milestone must carry the ~25ms spent producing it, got %dms; a stage "+
			"that reports zero cost cannot be found by a query that sums duration_ms",
			events[1].DurationMs)
	}
}

// A milestone that follows a TIMED event must not inherit that event's elapsed time. Differencing
// from the timed event's START would bill the model's inference to whatever stage came next --
// which is the misattribution this release fixed elsewhere, reintroduced from the other side.
func TestRecordEvent_DoesNotInheritTheModelsElapsedTime(t *testing.T) {
	dr := NewTurnDiagnosticsRecorder("s", "t-no-inherit", "api")

	// A model attempt that started 5 seconds ago and has just finished.
	dr.RecordTimedEvent("model_attempt_finished", "ok", "", "", time.Now().Add(-5*time.Second), "",
		map[string]any{"latency_ms": int64(5000)})
	// A genuine framework milestone, deliberately NOT tool_call_finished: that event concludes
	// work the framework only waited on, so production records it timed (see
	// loop_wait_attribution_test.go). Using it as the example here would pin a shape the code no
	// longer produces, and would read as an endorsement of measuring a tool's cost by gap.
	dr.RecordEvent("context_pressure_assessed", "ok", "", "", nil)

	_, events, ok := dr.SnapshotForFlush("ok")
	if !ok {
		t.Fatal("SnapshotForFlush returned ok=false")
	}
	if len(events) < 2 {
		t.Fatalf("want 2 events, got %d", len(events))
	}
	if events[1].DurationMs > 1000 {
		t.Errorf("the milestone after a 5s model attempt reported %dms of its own; it must measure "+
			"from the previous event's END, or the model's time is billed to the framework",
			events[1].DurationMs)
	}
}
