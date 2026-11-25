package llm

import "testing"

// The pipeline sender cannot set PromptDispatch.DecodeTokensPerSec: the rate reaches the
// benchmark only through PhaseTimings. Before this fallback existed the field had no writer on
// that path at all, so the scorecard had nothing measured to show and fell back to an estimate
// taken over total latency. This test fails if that regression returns.
func TestReportedDecodeTokensPerSec_FallsBackToPhaseTimings(t *testing.T) {
	d := PromptDispatch{PhaseTimings: &ExercisePhaseTimings{DecodeTokensPerSec: 19.4}}
	if got := reportedDecodeTokensPerSec(d); got != 19.4 {
		t.Errorf("phase-timings fallback: got %v, want 19.4", got)
	}

	// A sender that reports directly is authoritative over the aggregate.
	d.DecodeTokensPerSec = 21.0
	if got := reportedDecodeTokensPerSec(d); got != 21.0 {
		t.Errorf("direct field: got %v, want 21.0", got)
	}
}

// Unreported must stay zero. A derived stand-in here is exactly the defect this file replaced.
func TestReportedRates_UnreportedIsZero(t *testing.T) {
	empty := PromptDispatch{ResponseText: "a long answer that an estimator would happily count"}
	if got := reportedDecodeTokensPerSec(empty); got != 0 {
		t.Errorf("decode rate with no runtime report: got %v, want 0", got)
	}
	if got := reportedPrefillMs(empty); got != 0 {
		t.Errorf("prefill with no runtime report: got %v, want 0", got)
	}
}

func TestReportedPrefillMs_ReadsPhaseTimings(t *testing.T) {
	d := PromptDispatch{PhaseTimings: &ExercisePhaseTimings{PrefillMs: 11748.085}}
	if got := reportedPrefillMs(d); got != 11748.085 {
		t.Errorf("got %v, want 11748.085", got)
	}
}
