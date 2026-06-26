package pipeline

import (
	"strings"
	"testing"
)

// TestPromptAsksOperationalStatus pins the #9 guard that keeps Conversation Mode from
// suppressing status when the user is DIRECTLY asking about it: diagnostic/status
// questions are detected (so the suppression injection is skipped), while genuine
// lightweight greetings are not (so brevity suppression still applies to them).
func TestPromptAsksOperationalStatus(t *testing.T) {
	diagnostic := []string{
		"is anything broken?",
		"are you working?",
		"any errors?",
		"is everything ok?",
		"what's wrong?",
		"is the system functioning?",
		"anything down?",
		"is it working right now?",
		"any issues on your end?",
	}
	for _, p := range diagnostic {
		if !promptAsksOperationalStatus(strings.ToLower(p)) {
			t.Errorf("diagnostic/status question not detected (would wrongly suppress status): %q", p)
		}
	}

	social := []string{
		"hello",
		"hi there",
		"what's the good word?",
		"how are you?",
		"thanks!",
		"good morning",
	}
	for _, p := range social {
		if promptAsksOperationalStatus(strings.ToLower(p)) {
			t.Errorf("social greeting wrongly treated as a status question (would skip brevity): %q", p)
		}
	}
}
