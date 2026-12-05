package llm

import (
	"encoding/json"
	"io"
	"strings"
	"testing"
)

// Strata serves Qwen, whose chat template teaches the call shape
// <tool_call><function=NAME><parameter=KEY>value</parameter></function></tool_call>.
// When the model calls a tool the request did not offer, Strata does not parse it and returns the
// markup as plain content with finish_reason "stop". Recovery saw the <tool_call> marker but had no
// matcher for this shape, so the markup went to the user as the reply: twice on 2026-12-05 (11:17:42
// and 11:45:04, both browser_navigate, logged as tool_call_recovery_blocked). Recovered, the call
// reaches the loop, where the surface guard can load the tool or refuse it with a reason.
func TestQwenFunctionCallInContentIsRecovered(t *testing.T) {
	// The exact response Strata sent at 11:17:42 (provider_response_json, turn fd1a5f82).
	body := `{"id": "chatcmpl-aa7b1b9387a14224810b1f83", "object": "chat.completion", "model": "qwen3.8-flash-next-q2_0", "choices": [{"index": 0, "message": {"role": "assistant", "content": "<tool_call>\n<function=browser_navigate>\n<parameter=url>\nhttps://wttr.in/Funchal?format=j1\n</parameter>\n</function>\n</tool_call>", "reasoning_content": "Let me fetch the weather forecast from open-meteo for Madeira.\n"}, "finish_reason": "stop"}], "usage": {"prompt_tokens": 10258, "completion_tokens": 207}}`
	c := &Client{provider: &Provider{Format: FormatOpenAI}}
	resp, err := c.unmarshalResponse(io.NopCloser(strings.NewReader(body)), "")
	if err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(resp.ToolCalls) != 1 {
		t.Fatalf("recovered %d tool calls, want 1; the markup stays as the reply: %q", len(resp.ToolCalls), resp.Content)
	}
	if got := resp.ToolCalls[0].Function.Name; got != "browser_navigate" {
		t.Fatalf("recovered tool %q, want browser_navigate", got)
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(resp.ToolCalls[0].Function.Arguments), &args); err != nil {
		t.Fatalf("arguments are not JSON: %v", err)
	}
	if args["url"] != "https://wttr.in/Funchal?format=j1" {
		t.Fatalf("url argument = %v", args["url"])
	}
	if strings.Contains(resp.Content, "<function=") || strings.Contains(resp.Content, "<tool_call>") {
		t.Fatalf("call markup left in the reply text: %q", resp.Content)
	}
}

// The model can show the shape without calling it, for example in a fenced example. That is display,
// not a call, and must stay text, like every other recovered shape.
func TestQwenFunctionCallInAFenceIsNotRecovered(t *testing.T) {
	content := "The format is:\n```\n<tool_call>\n<function=send_email>\n<parameter=to>\nx@example.com\n</parameter>\n</function>\n</tool_call>\n```"
	if calls := ParseToolCallsFromText(content); len(calls) != 0 {
		t.Fatalf("a fenced example was recovered as %d call(s)", len(calls))
	}
}
