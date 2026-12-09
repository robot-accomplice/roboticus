package llm

import (
	"encoding/json"
	"testing"
)

// WHY. A short structured call on a local hybrid-reasoning model gets an empty answer when the
// reasoning phase uses up its token limit, so NoReasoning must reach the chat template. A cloud
// OpenAI-compatible API may reject unknown fields, so it must never be sent there.
func TestMarshalOpenAICompatible_NoReasoningLocalOnly(t *testing.T) {
	kwargs := func(local bool) any {
		c := &Client{provider: &Provider{IsLocal: local}}
		body, err := c.marshalOpenAICompatibleWithMessages(&Request{NoReasoning: true}, nil)
		if err != nil {
			t.Fatal(err)
		}
		var payload map[string]any
		_ = json.Unmarshal(body, &payload)
		return payload["chat_template_kwargs"]
	}
	if got, ok := kwargs(true).(map[string]any); !ok || got["enable_thinking"] != false {
		t.Fatalf("local: want enable_thinking=false, got %v", kwargs(true))
	}
	if got := kwargs(false); got != nil {
		t.Fatalf("cloud: want no chat_template_kwargs, got %v", got)
	}
}
