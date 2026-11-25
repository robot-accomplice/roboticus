// Code organization: test file split by responsibility (~500-line cap).
package llm

import (
	"encoding/json"
	"testing"
)

// A local chat route must send chat-template turn/EOS control tokens as stop sequences so a
// quantized local model cannot run generation past its turn into a hallucinated next turn
// (the same leak StripProviderControlTokens cleans from output). Cloud routes must not get
// them, and an explicit caller Stop must always win.
func TestMarshalOpenAICompatible_LocalRouteSetsStopSequences(t *testing.T) {
	req := &Request{Model: "bundled-llama.cpp", Messages: []Message{{Role: "user", Content: "hi"}}}

	// Local provider, no explicit Stop -> the control-token stops are injected.
	local := &Client{provider: &Provider{Format: FormatOpenAI, IsLocal: true}}
	stops := marshalStops(t, local, req)
	if len(stops) != len(localChatStopSequences) {
		t.Fatalf("local route stop = %v, want %v", stops, localChatStopSequences)
	}
	if !containsStr(stops, "<|im_start|>") || !containsStr(stops, "<|im_end|>") {
		t.Errorf("local stop sequences missing the ChatML turn markers: %v", stops)
	}

	// Cloud provider, no explicit Stop -> no stop injected (cloud applies its own template).
	cloud := &Client{provider: &Provider{Format: FormatOpenAI, IsLocal: false}}
	if stops := marshalStops(t, cloud, req); stops != nil {
		t.Errorf("cloud route must not inject local stop sequences, got %v", stops)
	}

	// Explicit caller Stop always wins, even on a local route.
	reqWithStop := &Request{Model: "bundled-llama.cpp", Messages: req.Messages, Stop: []string{"CUSTOM"}}
	if stops := marshalStops(t, local, reqWithStop); len(stops) != 1 || stops[0] != "CUSTOM" {
		t.Errorf("explicit Stop must be preserved, got %v", stops)
	}
}

// The OpenAI chat API accepts at most 4 stop strings, and a strict OpenAI-compatible local
// server enforces it: Strata (a bundled local provider) answers HTTP 400 "stop takes at most
// 4 strings" to every request that carries 5. llama.cpp accepts more, which hid the defect.
func TestLocalChatStopSequencesFitTheOpenAILimit(t *testing.T) {
	const openAIMaxStop = 4
	if n := len(localChatStopSequences); n > openAIMaxStop {
		t.Fatalf("localChatStopSequences has %d entries; strict OpenAI-compatible servers reject more than %d", n, openAIMaxStop)
	}
}

func marshalStops(t *testing.T, c *Client, req *Request) []string {
	t.Helper()
	data, err := c.marshalRequest(req)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	v, ok := raw["stop"]
	if !ok {
		return nil
	}
	arr := v.([]any)
	out := make([]string, len(arr))
	for i, s := range arr {
		out[i] = s.(string)
	}
	return out
}

func containsStr(ss []string, want string) bool {
	for _, s := range ss {
		if s == want {
			return true
		}
	}
	return false
}
