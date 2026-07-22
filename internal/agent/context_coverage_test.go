package agent

import (
	"strings"
	"testing"

	"roboticus/internal/llm"
)

func TestContextBuilder_SetSystemPrompt(t *testing.T) {
	cb := NewContextBuilder(DefaultContextConfig())
	cb.SetSystemPrompt("You are a helpful assistant.")

	sess := NewSession("s-sys", "a1", "Bot")
	sess.AddUserMessage("hello")
	req := cb.BuildRequest(sess)
	if !requestContains(req, "You are a helpful assistant.") {
		t.Error("the system prompt never reached the request; every turn would run without it")
	}
}

func TestContextBuilder_SetTools(t *testing.T) {
	cb := NewContextBuilder(DefaultContextConfig())
	sess := NewSession("s-tools", "a1", "Bot")
	sess.AddUserMessage("hello")

	// nil means NO TOOLS, and the request must say so rather than carrying a stale set. A body that
	// only checked for a panic would pass with the previous tools still attached.
	cb.SetTools([]llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "bash"}}})
	if got := len(cb.BuildRequest(sess).Tools); got != 1 {
		t.Fatalf("SetTools did not reach the request: %d tools, want 1", got)
	}
	cb.SetTools(nil)
	if got := len(cb.BuildRequest(sess).Tools); got != 0 {
		t.Errorf("SetTools(nil) left %d tool(s) on the request; the model is still offered a tool the caller withdrew", got)
	}
}

func TestContextBuilder_SetMemory(t *testing.T) {
	cb := NewContextBuilder(DefaultContextConfig())
	cb.SetMemory("some memory context")

	// A setter's contract is what it puts in front of the model, not that it returns without
	// panicking. Asserting on the built request is what makes this fail if SetMemory stops wiring
	// the memory through -- which a no-panic body could never notice.
	sess := NewSession("s-mem", "a1", "Bot")
	sess.AddUserMessage("hello")
	req := cb.BuildRequest(sess)
	if !requestContains(req, "some memory context") {
		t.Error("the memory set on the builder never reached the request; the model would not see it")
	}
}

func TestBuildSystemPrompt(t *testing.T) {
	cfg := PromptConfig{
		AgentName: "TestBot",
		Version:   "1.0",
	}
	prompt := BuildSystemPrompt(cfg)
	if prompt == "" {
		t.Error("system prompt should not be empty")
	}
	if len(prompt) < 50 {
		t.Errorf("system prompt too short: %d chars", len(prompt))
	}
}

func TestDefaultContextConfig_TokenBudget(t *testing.T) {
	cfg := DefaultContextConfig()
	if cfg.MaxTokens <= 0 {
		t.Error("max tokens should be positive")
	}
}

func TestNewContextBuilder(t *testing.T) {
	cfg := DefaultContextConfig()
	cb := NewContextBuilder(cfg)
	if cb == nil {
		t.Fatal("should not be nil")
	}
}

// requestContains reports whether any message in the request carries the text. Used by the
// context-builder setter tests, which assert on what the model would actually see rather than on
// the absence of a panic.
func requestContains(req *llm.Request, want string) bool {
	if req == nil {
		return false
	}
	for _, m := range req.Messages {
		if strings.Contains(m.Content, want) {
			return true
		}
	}
	return false
}
