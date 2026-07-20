package llm

import "testing"

// Baselines measured under an older grading regime must be REFUSED as router priors, not
// used with the authority of a measurement. v1.6.0 rewrote the CODING and TOOL_USE graders
// while exercise_baselines.go was untouched since v1.5.1, so the shipped numbers describe a
// grader that no longer exists: phi-4-mini's 0.0333 CODING prior is an artifact of the very
// defect this release fixed, and it outranked-by-15x nothing at all (no prior = 0.5).
func TestStaleRegimeBaselinesAreRefusedAsPriors(t *testing.T) {
	if CommonIntentBaselinesRegime == ExerciseGradingRegime {
		// If someone re-measured and stamped the regime, priors SHOULD be live again.
		if got := LookupBaselineQuality("deepseek/deepseek-v4-flash"); !got.Known {
			t.Fatal("with a matching regime, measured baselines must be usable as priors")
		}
		return
	}
	// Regimes differ (today's state): every lookup must report no baseline data, so the
	// caller falls back to its neutral no-evidence prior.
	for _, m := range []string{
		"deepseek/deepseek-v4-flash",
		"llama-cpp/phi-4-mini",
		"openrouter/openai/gpt-4o-mini",
	} {
		if got := LookupBaselineQuality(m); got.Known {
			t.Errorf("stale-regime baseline for %q must not be used as a prior (quality %.4f)", m, got.AvgQuality)
		}
	}
}
