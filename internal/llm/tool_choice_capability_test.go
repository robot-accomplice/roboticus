package llm

import "testing"

// TestModelRejectsRequiredToolChoice pins Defect B (tool_choice): reasoner-class
// models reject tool_choice=required ("does not support this tool_choice"), so the
// framework must downgrade to auto for them instead of sending a guaranteed-400
// request.
func TestModelRejectsRequiredToolChoice(t *testing.T) {
	reject := []string{
		"deepseek/deepseek-reasoner", "deepseek-reasoner", "deepseek/deepseek-r1",
		"openai/o1", "openai/o1-preview", "openrouter/openai/o3-mini", "x/o3",
		// moonshot kimi (k2 family) runs with thinking enabled and returns 400
		// "tool_choice 'required' is incompatible with thinking enabled".
		"moonshot/kimi-k2.6", "moonshot/kimi-k2-turbo-preview", "moonshot/kimi-latest",
		// AI21 Jamba accepts required on the wire but returns prose with no tool calls.
		"openrouter/ai21/jamba-large-1.7", "ai21/jamba-large-1.7",
	}
	for _, m := range reject {
		if !modelRejectsRequiredToolChoice(m) {
			t.Errorf("%q should reject required tool_choice", m)
		}
	}
	ok := []string{
		"deepseek/deepseek-v4-pro", "deepseek/deepseek-v4-flash",
		"ollama/qwen3.5:35b-a3b", "openai/gpt-4o-mini", "anthropic/claude-x",
	}
	for _, m := range ok {
		if modelRejectsRequiredToolChoice(m) {
			t.Errorf("%q should NOT reject required tool_choice", m)
		}
	}
}

// TestOpenAICompatibleToolChoice_DowngradesForReasoner pins the integration: on a
// provider that honors required tool_choice, a reasoner model still gets auto.
func TestOpenAICompatibleToolChoice_DowngradesForReasoner(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatOpenAI}}
	if got := c.openAICompatibleToolChoice(ToolChoiceRequired, "deepseek/deepseek-reasoner"); got != string(ToolChoiceAuto) {
		t.Fatalf("reasoner model: tool_choice = %q, want auto", got)
	}
	if got := c.openAICompatibleToolChoice(ToolChoiceRequired, "deepseek/deepseek-v4-pro"); got != string(ToolChoiceRequired) {
		t.Fatalf("tool-capable model: tool_choice = %q, want required", got)
	}
	if got := c.openAICompatibleToolChoice(ToolChoiceRequired, "openrouter/ai21/jamba-large-1.7"); got != string(ToolChoiceAuto) {
		t.Fatalf("jamba model: tool_choice = %q, want auto", got)
	}
}

// TestClientHonorsRequiredToolChoice_MirrorsDowngrade pins the service-layer
// ignored-required guard: when openAICompatibleToolChoice downgrades to auto
// (reasoner/kimi class), clientHonorsRequiredToolChoice must return false so a
// prose-only response is not misclassified as "ignored tool_choice=required".
func TestClientHonorsRequiredToolChoice_MirrorsDowngrade(t *testing.T) {
	client := &Client{provider: &Provider{Format: FormatOpenAI}}
	if clientHonorsRequiredToolChoice(client, "moonshot/kimi-k2.7-code") {
		t.Fatal("kimi model downgrades required to auto; honors-required must be false")
	}
	if clientHonorsRequiredToolChoice(client, "deepseek/deepseek-reasoner") {
		t.Fatal("reasoner model downgrades required to auto; honors-required must be false")
	}
	if !clientHonorsRequiredToolChoice(client, "deepseek/deepseek-v4-pro") {
		t.Fatal("tool-capable model should honor required tool_choice")
	}
	if clientHonorsRequiredToolChoice(client, "openrouter/ai21/jamba-large-1.7") {
		t.Fatal("jamba downgrades required to auto; honors-required must be false")
	}
	ollama := &Client{provider: &Provider{Format: FormatOllama}}
	if clientHonorsRequiredToolChoice(ollama, "ollama/qwen3:14b") {
		t.Fatal("ollama provider downgrades required to auto; honors-required must be false")
	}
}
