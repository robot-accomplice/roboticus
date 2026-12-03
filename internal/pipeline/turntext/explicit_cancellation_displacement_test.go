package turntext

import "testing"

// PRECISION GUARD. isExplicitCancellation must distinguish a cancellation speech
// act from a continuation that merely CONTAINS a lexicon word. WHY this matters:
// the cancellation path clears the pending action entirely, so a false positive
// silently drops live work. "stop at the third file" refines HOW to run the
// pending action — the marker "stop" must GOVERN the utterance to count, not just
// open it. If the detector regresses to a bare prefix match (the loose
// isClearlyNegativeContinuation behavior), the trailing-object case flips to true
// and this fails RED.
func TestIsExplicitCancellation_PrecisionAndCoverage(t *testing.T) {
	cancellations := []string{
		"cancel", "stop", "never mind", "cancel that", "stop that",
		"don't do that", "forget it", "scratch that",
		"check the air quality instead", "do the flight check instead",
	}
	for _, msg := range cancellations {
		if !IsExplicitCancellation(msg) {
			t.Errorf("expected %q to read as an explicit cancellation/redirection", msg)
		}
	}

	continuations := []string{
		// Lexicon word opens the utterance but governs an in-task object, not a
		// cancellation of the pending action.
		"stop at the third file",
		"cancel the third subscription",
		// No cancellation marker at all.
		"continue with the next file",
		"yes please proceed",
		"check the second directory",
	}
	for _, msg := range continuations {
		if IsExplicitCancellation(msg) {
			t.Errorf("expected %q to NOT read as a cancellation (it refines/continues the task)", msg)
		}
	}
}
