package pipeline

import "testing"

// An explicit topic change must break live-info (web-read) inheritance, even when
// the turn opens with a correction-shaped cue. Regression for the cron tool being
// dropped because "Actually, let's move on to another subject: <cron question>"
// inherited the prior crypto/web-research routing.
func TestLooksLikeFreshExternalInfoContinuation_TopicChangeBreaksInheritance(t *testing.T) {
	topicChanges := []string{
		"Actually, let's move on to another subject: what can you tell me about the health of your cron jobs?",
		"let's move on to a different topic — your scheduled jobs",
		"On a different note, how are your cron jobs doing?",
		"Unrelated question: list your tasks",
	}
	for _, c := range topicChanges {
		if LooksLikeFreshExternalInfoContinuation(c) {
			t.Errorf("explicit topic change must NOT inherit prior live-info routing: %q", c)
		}
	}

	// Genuine corrections/continuations (no topic switch) must still be preserved.
	continuations := []string{
		"Actually, I meant Meyrin, not Mayran",
		"no, I said Acme",
		"show me the sources you used",
	}
	for _, c := range continuations {
		if !LooksLikeFreshExternalInfoContinuation(c) {
			t.Errorf("genuine correction/continuation must still inherit: %q", c)
		}
	}
}
