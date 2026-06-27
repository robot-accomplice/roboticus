package llm

import "testing"

// TestExerciseRunShouldBackOff pins F5/F6: the exerciser must suspend a model's
// run on an open breaker (immediately) or repeated provider timeouts (after the
// second), instead of burning a full ~75s timeout per prompt against a known-
// failing route and holding the breaker open so it never recovers. Unreachable/
// runner failures keep their own (permanent-suppression) path; quality and
// contract failures must NOT back off (they are real measurements).
func TestExerciseRunShouldBackOff(t *testing.T) {
	cases := []struct {
		name                string
		class               ExerciseOutcomeClass
		consecutiveTimeouts int
		wantBackoff         bool
		wantReason          string
	}{
		{"circuit_open_immediate", ExerciseOutcomeCircuitOpen, 0, true, "circuit breaker open"},
		{"first_timeout_no_backoff", ExerciseOutcomeProviderTimeout, 1, false, ""},
		{"second_timeout_backs_off", ExerciseOutcomeProviderTimeout, 2, true, "model too slow (repeated timeouts)"},
		{"quality_failure_no_backoff", ExerciseOutcomeQualityGateFailure, 5, false, ""},
		{"invalid_request_no_backoff", ExerciseOutcomeInvalidRequest, 5, false, ""},
		{"credit_no_backoff", ExerciseOutcomeCreditExhausted, 5, false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotBackoff, gotReason := exerciseRunShouldBackOff(tc.class, tc.consecutiveTimeouts)
			if gotBackoff != tc.wantBackoff || gotReason != tc.wantReason {
				t.Fatalf("exerciseRunShouldBackOff(%v, %d) = (%v, %q), want (%v, %q)",
					tc.class, tc.consecutiveTimeouts, gotBackoff, gotReason, tc.wantBackoff, tc.wantReason)
			}
		})
	}
}
