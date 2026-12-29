package agent

import (
	"fmt"
	"strings"
	"testing"
)

// KOP-175. The pipeline loads the last 50 persisted messages, a count with no relation to tokens.
// Measured per-message cost is 233 tokens at the median and 1,370 at p90, so 50 messages at p90 are
// about 5.6x a 16k window's input budget. The builder used to pick ONE compaction stage for the whole
// history from that ratio, and above 4x the stage was StageSkeleton: every message, the newest
// included, became "[user message]" or "[assistant message]". The request then used 341 of 12,288
// tokens and the model saw no conversation at all, while about 8 recent messages fit verbatim.
//
// The newest history is what the user's next message refers to, so it must reach the model as
// written while it fits. Only the older history that does not fit may be compacted.
func TestBuildRequest_LongHistoryKeepsNewestVerbatim(t *testing.T) {
	const p90Tokens = 1370
	cfg := DefaultContextConfig()
	cfg.ModelContextWindow = 16384
	cb := NewContextBuilder(cfg)
	budget := cfg.windowBudget()
	cpt := len(strings.Repeat("x", 3000)) / cb.estimateTokens(strings.Repeat("x", 3000))

	sess := NewSession("s-175", "agent-id", "Test")
	answers := make([]string, 0, 25)
	for i := range 25 {
		sess.AddUserMessage(historyProse(fmt.Sprintf("question %d.", i), p90Tokens*cpt))
		answer := historyProse(fmt.Sprintf("answer %d.", i), p90Tokens*cpt)
		answers = append(answers, answer)
		sess.AddAssistantMessage(answer, nil)
	}
	const prompt = "Which renewal did we approve in the last answer?"
	sess.AddUserMessage(prompt)

	req := cb.BuildRequest(sess)
	total := 0
	for _, m := range req.Messages {
		total += cb.estimateTokens(m.Content)
	}
	if total > budget {
		t.Fatalf("request assembled %d tokens against a %d-token input budget", total, budget)
	}
	if !messagesContain(req.Messages, prompt) {
		t.Fatal("the user's request was dropped")
	}
	if !messagesContain(req.Messages, answers[len(answers)-1]) {
		t.Fatalf("the newest answer did not ship verbatim; the user's question refers to it (request %d of %d tokens)", total, budget)
	}
	// The history is not starved: what fits verbatim ships, so the request fills most of the
	// budget instead of a few placeholder lines.
	if total < budget/2 {
		t.Errorf("request used %d of %d tokens; history was compacted that would have fit", total, budget)
	}
}

// historyProse returns n bytes of word-varied text that opens with a unique marker.
func historyProse(marker string, n int) string {
	words := []string{"the", "invoice", "from", "Acme", "was", "approved", "on", "Tuesday", "after", "review", "budget", "meeting", "decided", "contract", "renewal", "quarterly"}
	var b strings.Builder
	b.WriteString(marker)
	for i := 0; b.Len() < n; i++ {
		b.WriteByte(' ')
		b.WriteString(words[(i*7+i/5+len(marker))%len(words)])
	}
	return b.String()
}
