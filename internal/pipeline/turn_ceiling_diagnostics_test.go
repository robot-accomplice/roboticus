package pipeline

import (
	"context"
	"testing"
	"time"

	"roboticus/internal/pipeline/guards"
	"roboticus/internal/pipeline/trace"
	"roboticus/internal/pipeline/turndiag"
)

// ceilingDiagnostics drives the guard-outcome diagnostics for a turn that stopped at the ceiling and
// returns the recorded summary and events.
//
// guardRetried is the parameter that matters: it is what the diagnostic block used to be nested
// inside, and the PRIMARY case is guardRetried=false.
func ceilingDiagnostics(t *testing.T, guardRetried bool, ceilingHit bool) (turndiag.TurnDiagnosticSummary, []turndiag.TurnDiagnosticEvent) {
	t.Helper()
	p := &Pipeline{} // no store: storeTurnDiagnostics is a no-op, the recorder still records
	dr := turndiag.NewTurnDiagnosticsRecorder("sess-1", "turn-1", "api")
	run := GuardRetryRun{
		TurnCeilingHit: ceilingHit,
		Turns:          100,
		Content:        "here is what I managed before running out of turns",
		GuardRetryCount: func() int {
			if guardRetried {
				return 1
			}
			return 0
		}(),
	}
	p.recordGuardOutcomeDiagnostics(context.Background(), NewSession("sess-1", "a1", "Bot"), PresetAPI(),
		trace.NewTraceRecorder(), dr, run, guards.ApplyResult{}, guardRetried, nil, time.Now())

	summary, events, ok := dr.SnapshotForFlush("")
	if !ok {
		t.Fatal("diagnostics recorder produced no snapshot")
	}
	return summary, events
}

func hasEvent(events []turndiag.TurnDiagnosticEvent, eventType string) bool {
	for _, e := range events {
		if e.Type == eventType {
			return true
		}
	}
	return false
}

// THE DEFECT (KOP-104 (#338)), and the case that matters most: a run that exhausts its turn budget on the
// FIRST attempt, with no guard ever firing.
//
// The ceiling block was nested inside `if dr != nil && guardRetried`. guard_retry.go sets
// run.TurnCeilingHit and returns immediately -- it never sets GuardRetried -- so on the primary path
// the outer condition was false, the block was skipped, and neither the event nor the diagnosis was
// ever written. A partial answer salvaged at the ceiling was recorded in RCA as an ordinary
// successful turn: exactly the outcome the code comment claims to prevent.
//
// It was a functional bug wearing an accurate-sounding comment, and grep found only the single write
// site with no test anywhere near it.
func TestTurnCeiling_DiagnosticFiresWithNoGuardRetry(t *testing.T) {
	summary, events := ceilingDiagnostics(t, false, true)

	if !hasEvent(events, "turn_ceiling_partial_answer") {
		t.Errorf("no turn_ceiling_partial_answer event on the primary path: a partial answer is recorded as an ordinary success, got %+v", events)
	}
	if summary.PrimaryDiagnosis != "turn_ceiling_partial_answer" {
		t.Errorf("primary_diagnosis = %q, want turn_ceiling_partial_answer: RCA cannot distinguish this turn from a completed one", summary.PrimaryDiagnosis)
	}
}

// The path that DID work must keep working. A ceiling stop that also involved a guard retry has to
// record both facts, not trade one for the other.
func TestTurnCeiling_DiagnosticStillFiresAlongsideAGuardRetry(t *testing.T) {
	summary, events := ceilingDiagnostics(t, true, true)

	if !hasEvent(events, "turn_ceiling_partial_answer") {
		t.Error("the ceiling diagnostic was lost on the guard-retry path")
	}
	if !hasEvent(events, "guard_retry_scheduled") {
		t.Error("the guard-retry event was lost while fixing the ceiling one")
	}
	if summary.PrimaryDiagnosis != "turn_ceiling_partial_answer" {
		t.Errorf("primary_diagnosis = %q, want turn_ceiling_partial_answer", summary.PrimaryDiagnosis)
	}
}

// A turn that did NOT hit the ceiling must not be labelled as one. A diagnosis that fires on healthy
// turns is worse than none: it makes every RCA search for real ceiling stops return noise.
func TestTurnCeiling_NoDiagnosisWhenTheCeilingWasNotHit(t *testing.T) {
	summary, events := ceilingDiagnostics(t, false, false)

	if hasEvent(events, "turn_ceiling_partial_answer") {
		t.Error("a turn that finished normally was labelled as a ceiling stop")
	}
	if summary.PrimaryDiagnosis == "turn_ceiling_partial_answer" {
		t.Error("primary_diagnosis claims a ceiling stop on a turn that did not hit the ceiling")
	}
}
