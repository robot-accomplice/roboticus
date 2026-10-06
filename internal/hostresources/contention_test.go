package hostresources

import (
	"strings"
	"testing"
)

// The exact snapshot from the invalidated Qwen3-30B run must be judged contended.
//
// Encodes WHY with real recorded state rather than invented numbers: these values
// come from exercise_results.resource_start_json for that run. The row evidence
// was collected correctly and stored correctly, and still the report said "average
// quality 0.716" with nothing marking the host as thrashing. Two delegation rows
// timed out at ~890s under it. Collecting evidence nobody interprets is the defect
// this closes.
func TestAssessContention_FlagsTheRunThatWasInvalidated(t *testing.T) {
	actual := Snapshot{
		CollectedAt:       "2026-07-29T09:25:03Z",
		Load1:             43.47,
		Load5:             25.36,
		MemoryUsedPercent: 93.77,
		SwapUsedPercent:   97.34,
		SwapUsedBytes:     19858325504,
	}
	got := AssessContention(actual, 10)
	if !got.Contended {
		t.Fatal("the recorded thrash was judged fit to measure under; swap was 97% and load 43")
	}
	joined := strings.Join(got.Reasons, " | ")
	for _, want := range []string{"swap", "memory", "load"} {
		if !strings.Contains(joined, want) {
			t.Errorf("reasons omit %q, so an operator cannot see what disqualified the run: %s", want, joined)
		}
	}
}

// A quiet host must pass, or the check is just noise that gets switched off.
func TestAssessContention_QuietHostPasses(t *testing.T) {
	quiet := Snapshot{
		CollectedAt:       "2026-07-29T13:00:00Z",
		Load1:             1.76,
		MemoryUsedPercent: 62.0,
		SwapUsedPercent:   12.0,
	}
	if got := AssessContention(quiet, 10); got.Contended {
		t.Fatalf("a quiet host was flagged: %v", got.Reasons)
	}
}

// Absent evidence must not read as a quiet host.
//
// Encodes WHY: "no snapshot" and "a good snapshot" are different states, and
// collapsing them would let a run with broken sampling claim clean conditions.
func TestAssessContention_EmptySnapshotIsUnknownNotQuiet(t *testing.T) {
	got := AssessContention(Snapshot{}, 10)
	if got.Contended {
		t.Error("an empty snapshot must not fail a run outright")
	}
	if len(got.Reasons) == 0 {
		t.Fatal("an empty snapshot recorded no reason, so it is indistinguishable from a measured quiet host")
	}
}

// The verdict must reflect the WORST moment, not the first or the average.
//
// Encodes WHY: a host that degrades partway through a run, which is what happens
// when a co-resident session starts up, invalidates the rows measured after that
// point. Averaging or first-sampling would report the run as clean.
func TestWorstContention_TakesTheWorstMomentNotTheFirst(t *testing.T) {
	quietThenThrash := []Snapshot{
		{CollectedAt: "t0", Load1: 1.0, MemoryUsedPercent: 40, SwapUsedPercent: 5},
		{CollectedAt: "t1", Load1: 2.0, MemoryUsedPercent: 45, SwapUsedPercent: 8},
		{CollectedAt: "t2", Load1: 43.5, MemoryUsedPercent: 94, SwapUsedPercent: 97},
	}
	got := WorstContention(quietThenThrash, 10)
	if !got.Contended {
		t.Fatal("a run that started quiet and ended thrashing was reported clean; the later rows are invalid")
	}
}
