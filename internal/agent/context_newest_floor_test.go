package agent

import (
	"strings"
	"testing"

	"roboticus/internal/llm"
)

// On 2026-12-05 (turn 4576f425) the system prompt (5285 tokens) and tool definitions (7087) cost
// more than the 12288-token input budget, so the room for evidence was negative (-531). The result
// the model had just received was replaced by a stub that said "call recall_memory with tool_call_id
// X to retrieve the output". The recall's own result was stubbed the same way, and the model recalled
// recalls for 26 steps and 71 minutes; the request was ~10k tokens against a 32768-token window.
// The newest result is what the turn reasons from next, so it must always show its head. The input
// budget is a soft target; the model window is the hard limit, and the dispatch guard enforces it.
func TestBuildRequest_NewestResultShowsItsHeadWhenOverheadExceedsBudget(t *testing.T) {
	cfg := DefaultContextConfig()
	cfg.ModelContextWindow = 16384
	cb := NewContextBuilder(cfg)
	cb.SetSystemPrompt(strings.Repeat("system ", 7200))

	sess := NewSession("s-floor", "agent-id", "Test")
	sess.AddUserMessage("We are on easyjet flight EZS1467")
	sess.AddAssistantMessage("", []llm.ToolCall{{ID: "fetch-1",
		Function: llm.ToolCallFunc{Name: "http_fetch", Arguments: `{"url":"https://example.test/EZS1467"}`}}})
	sess.AddToolResult("fetch-1", "http_fetch", "EZS1467 departs GVA 13:45, arrives FNC 16:05. "+strings.Repeat("filler ", 300), false)

	req := cb.BuildRequest(sess)
	if !messagesContain(req.Messages, "EZS1467 departs GVA 13:45") {
		t.Fatal("the newest tool result was replaced by a stub; the model can only recall it, and the recall is stubbed again")
	}
}
