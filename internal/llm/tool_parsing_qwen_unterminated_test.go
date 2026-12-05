package llm

import (
	"encoding/json"
	"io"
	"strings"
	"testing"
)

// On 2026-12-05 (turn f5d2fe9a, 21:58:32) Strata returned a ghola call as plain content: the request
// did not offer ghola. The text stopped inside the body parameter, with finish_reason "stop", so no
// matcher recovered it (logged tool_call_recovery_blocked), and the unfinished markup went to the
// user as the reply. An unfinished call at the end of the model's own text is not an answer.
func TestUnterminatedQwenCallIsNotTheReply(t *testing.T) {
	// The exact content stored as the reply (session_messages, 21:58:32).
	content := "<tool_call>\n<function=ghola>\n<parameter=url>\nhttps://overpass-api.de/api/interpreter\n</parameter>\n<parameter=method>\nPOST\n</parameter>\n<parameter=headers>\n{\"Content-Type\": \"application/x-www-form-urlencoded\", \"User-Agent\": \"Duncan/1.0 (travel research)\"}\n</parameter>\n<parameter=body>\n[out:json][timeout:25];node(around:1200,32.63740,-16.93440)[amenity~\"\n"
	quoted, _ := json.Marshal(content)
	body := `{"choices": [{"index": 0, "message": {"role": "assistant", "content": ` + string(quoted) + `}, "finish_reason": "stop"}]}`
	c := &Client{provider: &Provider{Format: FormatOpenAI}}
	resp, err := c.unmarshalResponse(io.NopCloser(strings.NewReader(body)), "")
	if err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if strings.Contains(resp.Content, "<tool_call>") || strings.Contains(resp.Content, "<function=") {
		t.Fatalf("unfinished call markup stays as the reply: %q", resp.Content)
	}
}

// A fenced example that the model writes on purpose stays text, finished or not.
func TestUnterminatedQwenCallInAFenceStaysText(t *testing.T) {
	content := "Ghola calls look like this:\n```\n<tool_call>\n<function=ghola>\n<parameter=url>\n"
	if got := stripUnterminatedToolCall(content); got != content {
		t.Fatalf("a fenced example was cut: %q", got)
	}
}
