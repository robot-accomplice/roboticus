package memory

import "testing"

// Recall-hygiene (#18): pure greetings, bare acknowledgements, and bot self-status must NOT
// be stored as durable working memory. Storing them makes them recallable, and on a small
// local model they get recalled and re-emitted — the self-reinforcing greeting/status loop.
// The predicate must be HIGH-PRECISION: it encodes WHY by asserting that any reply carrying a
// real fact (even short, even greeting-prefixed) is KEPT, so we never silently drop load-bearing
// recall (memory-as-brain).
func TestShouldSkipLowValueTurnSummary(t *testing.T) {
	skip := []string{
		"Hi there!",
		"Hello! How can I help you today?",
		"Hey there, how can I assist?",
		"Good morning!",
		"You're welcome!",
		"Happy to help.",
		"I'm doing well, thanks for asking!",
		"As an AI, I'm here to help.",
		"Is there anything else I can help with?",
		"   ",
	}
	for _, s := range skip {
		if !shouldSkipLowValueTurnSummary(s) {
			t.Errorf("expected low-value reply to be skipped: %q", s)
		}
	}

	keep := []string{
		"Hello, your account balance is $42.17.",                        // greeting-prefixed real content
		"The current time in Geneva is 14:32.",                          // substantive short fact
		"Yes, 5 + 5 = 10.",                                              // short but load-bearing
		"I couldn't find any errors in the logs for the last 24 hours.", // real negative observation (out of scope)
		"Here are your three most recent unread emails: ...",            // substantive
		"Good news: the deploy succeeded and all health checks pass.",   // starts with 'good' but not a greeting
	}
	for _, s := range keep {
		if shouldSkipLowValueTurnSummary(s) {
			t.Errorf("expected substantive reply to be KEPT (not skipped): %q", s)
		}
	}
}
