package pipeline

import "testing"

// TestIsCapturableUnresolvedQuestion pins the P2 fix: the autonomy loop should not
// record polite declines, acknowledgments, or bare internal IDs as "unresolved
// questions" and then autonomously inspect them every tick. Recorded prod
// over-captures: "thanks, but I don't need that", "working_memory:<hash>".
func TestIsCapturableUnresolvedQuestion(t *testing.T) {
	notQuestions := []string{
		"thanks, but I don't need that",
		"no thanks",
		"never mind",
		"all set",
		"working_memory:cbb0f80b2b1ba1d185bb6c51429fbc02",
		"session:8faa17de3b475d7aa22e3283862f00ca",
		"",
	}
	for _, s := range notQuestions {
		if isCapturableUnresolvedQuestion(s) {
			t.Errorf("must NOT capture %q as an unresolved question", s)
		}
	}
	realQuestions := []string{
		"which failover route still needs verification",
		"identify the missing wallet configuration value",
		"confirm whether the migration completed",
	}
	for _, s := range realQuestions {
		if !isCapturableUnresolvedQuestion(s) {
			t.Errorf("must capture genuine open subgoal %q", s)
		}
	}
}
