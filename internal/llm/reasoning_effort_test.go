package llm

import (
	"encoding/json"
	"testing"
)

func TestBuildOpenAIPayload_ReasoningEffort(t *testing.T) {
	c := &Client{provider: &Provider{Name: "strata", Format: FormatOpenAI, IsLocal: true}}

	withEffort, err := c.marshalRequest(&Request{
		Model:           "qwen3",
		Messages:        []Message{{Role: "user", Content: "hi"}},
		ReasoningEffort: "low",
	})
	if err != nil {
		t.Fatalf("marshalRequest with effort: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(withEffort, &payload); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if got := payload["reasoning_effort"]; got != "low" {
		t.Fatalf("reasoning_effort = %v, want \"low\"", got)
	}

	withoutEffort, err := c.marshalRequest(&Request{
		Model:    "qwen3",
		Messages: []Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("marshalRequest without effort: %v", err)
	}
	payload = nil
	if err := json.Unmarshal(withoutEffort, &payload); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if _, exists := payload["reasoning_effort"]; exists {
		t.Fatalf("reasoning_effort should be omitted when unset, got %v", payload["reasoning_effort"])
	}
}
