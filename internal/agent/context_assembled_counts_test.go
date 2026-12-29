package agent

import (
	"strings"
	"testing"
)

// The context snapshot must describe the request that shipped. When the budget trims history,
// the assembled depth is below the session's message count; a count taken from the raw session
// (the old pipeline estimate) reports history the model never saw.
func TestBuildRequest_RecordsTheAssembledCountsNotTheSessions(t *testing.T) {
	cfg := DefaultContextConfig()
	cfg.MaxTokens = 4000
	cb := NewContextBuilder(cfg)
	cb.SetSystemPrompt("stable system framework prose")
	sess := NewSession("s1", "agent-id", "Test")
	filler := strings.Repeat("word ", 300)
	for i := 0; i < 30; i++ {
		sess.AddUserMessage("question " + filler)
		sess.AddAssistantMessage("answer "+filler, nil)
	}
	sess.AddUserMessage("latest question")

	req := cb.BuildRequest(sess)
	got, ok := sess.AssembledContext()
	if !ok {
		t.Fatal("the build recorded no assembled counts")
	}
	shipped := 0
	for _, m := range req.Messages {
		if m.Role == "user" || m.Role == "assistant" {
			shipped++
		}
	}
	if got.HistoryDepth >= 61 || got.HistoryDepth == 0 || got.HistoryDepth > shipped {
		t.Fatalf("history depth = %d, shipped %d user/assistant messages of 61", got.HistoryDepth, shipped)
	}
	if got.Budget != cb.InputBudget() || got.SystemTokens == 0 {
		t.Fatalf("assembled = %+v, input budget %d", got, cb.InputBudget())
	}

	// A later build of the same turn (a tool round) keeps the first record.
	sess.AddAssistantMessage("more", nil)
	cb.BuildRequest(sess)
	if again, _ := sess.AssembledContext(); again != got {
		t.Fatalf("a second build replaced the first record: %+v", again)
	}
}
