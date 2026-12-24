package llm

import (
	"encoding/json"
	"testing"
)

func TestMarshalOpenAI_LocalProviderAppliesDefaultMaxTokens(t *testing.T) {
	local := &Client{provider: &Provider{Format: FormatOpenAI, IsLocal: true}}

	body, err := local.marshalOpenAICompatibleWithMessages(&Request{Model: "qwen"}, nil)
	if err != nil {
		t.Fatalf("marshal local default: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	got, ok := payload["max_tokens"].(float64)
	if !ok || int(got) != defaultLocalMaxTokens {
		t.Fatalf("local max_tokens = %v (ok=%v), want %d", payload["max_tokens"], ok, defaultLocalMaxTokens)
	}

	// Explicit MaxTokens always wins on local providers.
	bodyExplicit, err := local.marshalOpenAICompatibleWithMessages(&Request{Model: "qwen", MaxTokens: 512}, nil)
	if err != nil {
		t.Fatalf("marshal local explicit: %v", err)
	}
	var payloadExplicit map[string]any
	if err := json.Unmarshal(bodyExplicit, &payloadExplicit); err != nil {
		t.Fatalf("unmarshal explicit: %v", err)
	}
	if int(payloadExplicit["max_tokens"].(float64)) != 512 {
		t.Fatalf("explicit max_tokens = %v, want 512", payloadExplicit["max_tokens"])
	}

	// Cloud providers keep omitting max_tokens when req.MaxTokens == 0.
	cloud := &Client{provider: &Provider{Format: FormatOpenAI, IsLocal: false}}
	bodyCloud, err := cloud.marshalOpenAICompatibleWithMessages(&Request{Model: "gpt-4o"}, nil)
	if err != nil {
		t.Fatalf("marshal cloud: %v", err)
	}
	var payloadCloud map[string]any
	if err := json.Unmarshal(bodyCloud, &payloadCloud); err != nil {
		t.Fatalf("unmarshal cloud: %v", err)
	}
	if _, exists := payloadCloud["max_tokens"]; exists {
		t.Fatalf("cloud request should omit max_tokens when unset, got %v", payloadCloud["max_tokens"])
	}
}

// #361: With a 32768 context window and an 8496-token prompt, the local output cap
// must be derived from remaining window headroom (> 20000), not half of ContextBudget (6144).
func TestMarshalOpenAI_LocalProviderUsesRemainingWindowHeadroom(t *testing.T) {
	local := &Client{provider: &Provider{Format: FormatOpenAI, IsLocal: true}}

	req := &Request{
		Model:         "qwen3.6-35b-a3b",
		ContextBudget: 12288,
		ContextWindow: 32768,
		PromptTokens:  8496,
	}
	body, err := local.marshalOpenAICompatibleWithMessages(req, nil)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	got := int(payload["max_tokens"].(float64))
	want := CompletionBudgetForWindow(32768, 8496)
	if got != want {
		t.Fatalf("max_tokens = %d, want %d (window - prompt - margin)", got, want)
	}
	if got <= 20000 {
		t.Fatalf("max_tokens = %d, want > 20000 for 32768 window with 8496 prompt tokens", got)
	}
}
