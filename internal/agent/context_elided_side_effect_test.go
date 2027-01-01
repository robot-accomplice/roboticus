package agent

import (
	"fmt"
	"strings"
	"testing"

	"roboticus/internal/llm"
)

// On 2026-12-05 (turn bb9dd355) the agent sent an intro email, then searched and read mail. To fit
// the 12288-token budget the request builder dropped the send step whole, call and result, leaving
// only "Some earlier tool results from this turn were removed". The model could no longer see that
// it had sent the email, so it wrote and sent a second one to the same person ten minutes later.
// A dropped step that changed something outside the turn must stay named in the request, with how
// it came out, however tight the budget.
func TestBuildRequest_ElidedSendStaysVisible(t *testing.T) {
	cfg := DefaultContextConfig()
	cfg.ModelContextWindow = 16384
	cb := NewContextBuilder(cfg)
	cb.SetSystemPrompt(strings.Repeat("system ", 400))

	sess := NewSession("s-send", "agent-id", "Test")
	sess.AddUserMessage("Send an email introducing yourself to Ashley at ashley@example.com")
	sess.AddAssistantMessage("", []llm.ToolCall{{ID: "send-1",
		Function: llm.ToolCallFunc{Name: "send_email", Arguments: `{"to":"ashley@example.com","subject":"Intro"}`}}})
	sess.AddToolResult("send-1", "send_email", `Sent to ashley@example.com (subject "Intro").`+strings.Repeat(" detail", 600), false)
	for i := range 30 {
		id := fmt.Sprintf("search-%d", i)
		sess.AddAssistantMessage("", []llm.ToolCall{{ID: id,
			Function: llm.ToolCallFunc{Name: "search_mail", Arguments: fmt.Sprintf(`{"folder":"Sent","limit":%d}`, i+1)}}})
		sess.AddToolResult(id, "search_mail", strings.Repeat("message line ", 400), false)
	}

	req := cb.BuildRequest(sess)
	if !messagesContain(req.Messages, "send_email") || !messagesContain(req.Messages, "Sent to ashley@example.com") {
		t.Fatal("the request no longer shows that send_email ran and sent to ashley@example.com; the model will send again")
	}
}
