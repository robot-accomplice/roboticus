package pipeline

import "strings"

// isCapturableUnresolvedQuestion reports whether a subgoal is worth recording as
// an unresolved question for autonomous follow-up. Polite declines,
// acknowledgments, and bare internal identifiers are not open questions;
// recording them makes the autonomy loop inspect non-questions every tick (P2).
func isCapturableUnresolvedQuestion(subgoal string) bool {
	s := strings.ToLower(strings.TrimSpace(subgoal))
	if s == "" {
		return false
	}
	for _, prefix := range []string{"working_memory:", "session:", "task:", "entry_type:", "importance:"} {
		if strings.HasPrefix(s, prefix) {
			return false
		}
	}
	for _, decline := range []string{
		"no thanks", "no, thanks", "don't need", "do not need", "not needed",
		"never mind", "nevermind", "thanks, but", "thank you, but",
		"all set", "we're good", "that's all", "that is all",
	} {
		if strings.Contains(s, decline) {
			return false
		}
	}
	return true
}
