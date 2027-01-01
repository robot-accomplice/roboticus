package llm

import (
	"strings"
	"testing"
)

func TestParseToolCallsFromText_SingleCall(t *testing.T) {
	content := `I'll check the file for you.
{"tool_call": {"name": "bash", "params": {"command": "ls -la"}}}
Let me know if you need more.`

	calls := ParseToolCallsFromText(content)
	if len(calls) != 1 {
		t.Fatalf("got %d calls, want 1", len(calls))
	}
	if calls[0].Function.Name != "bash" {
		t.Errorf("name = %q, want bash", calls[0].Function.Name)
	}
}

func TestParseToolCallsFromText_MultipleCalls(t *testing.T) {
	content := `I need to check two things:
{"tool_call": {"name": "bash", "params": {"command": "cat file.txt"}}}
And also:
{"tool_call": {"name": "read_file", "params": {"path": "/tmp/test"}}}
Done.`

	calls := ParseToolCallsFromText(content)
	if len(calls) != 2 {
		t.Fatalf("got %d calls, want 2", len(calls))
	}
	if calls[0].Function.Name != "bash" {
		t.Errorf("calls[0].name = %q, want bash", calls[0].Function.Name)
	}
	if calls[1].Function.Name != "read_file" {
		t.Errorf("calls[1].name = %q, want read_file", calls[1].Function.Name)
	}
}

func TestParseToolCallsFromText_TruncatedJSON(t *testing.T) {
	// Simulates a response that was cut off mid-JSON.
	content := `{"tool_call": {"name": "bash", "params": {"command": "echo hello"`

	calls := ParseToolCallsFromText(content)
	if len(calls) != 1 {
		t.Fatalf("got %d calls, want 1 (truncation recovery)", len(calls))
	}
	if calls[0].Function.Name != "bash" {
		t.Errorf("name = %q, want bash", calls[0].Function.Name)
	}
}

func TestParseToolCallsFromText_NoToolCalls(t *testing.T) {
	content := "Just a regular response with no tool calls."
	calls := ParseToolCallsFromText(content)
	if len(calls) != 0 {
		t.Errorf("got %d calls, want 0", len(calls))
	}
}

func TestParseToolCallsFromText_FlexibleFieldNames(t *testing.T) {
	// Alternative field names: "arguments" instead of "params"
	content := `{"tool_call": {"tool_name": "write_file", "arguments": {"path": "/tmp/x", "content": "hi"}}}`

	calls := ParseToolCallsFromText(content)
	if len(calls) != 1 {
		t.Fatalf("got %d calls, want 1", len(calls))
	}
	if calls[0].Function.Name != "write_file" {
		t.Errorf("name = %q, want write_file", calls[0].Function.Name)
	}
}

func TestParseToolCallsFromText_FunctionCallMarker(t *testing.T) {
	content := `Let me fetch that.
{"functionCall":{"name":"web_search","parameters":{"query":"weather in Springfield Switzerland"}}}`

	calls := ParseToolCallsFromText(content)
	if len(calls) != 1 {
		t.Fatalf("got %d calls, want 1", len(calls))
	}
	if calls[0].Function.Name != "web_search" {
		t.Fatalf("name = %q, want web_search", calls[0].Function.Name)
	}
	if !strings.Contains(calls[0].Function.Arguments, "Springfield Switzerland") {
		t.Fatalf("arguments = %q, want query payload", calls[0].Function.Arguments)
	}
	stripped := StripToolCallsFromText(content)
	if strings.Contains(stripped, "functionCall") || strings.Contains(stripped, "web_search") {
		t.Fatalf("stripped content leaked functionCall payload: %q", stripped)
	}
	if stripped != "Let me fetch that." {
		t.Fatalf("stripped content = %q, want lead-in text", stripped)
	}
}

func TestParseToolCallsFromText_TruncatedFunctionCallMarker(t *testing.T) {
	content := `{"functionCall":{"name":"http_fetch","parameters":{"url":"https://example.com/weather"`

	calls := ParseToolCallsFromText(content)
	if len(calls) != 1 {
		t.Fatalf("got %d calls, want 1", len(calls))
	}
	if calls[0].Function.Name != "http_fetch" {
		t.Fatalf("name = %q, want http_fetch", calls[0].Function.Name)
	}
}

func TestParseToolCallsFromText_ShorthandName(t *testing.T) {
	// Shorthand: {"tool_call": "bash", "params": {"command": "ls"}}
	content := `{"tool_call": "bash", "params": {"command": "ls"}}`

	calls := ParseToolCallsFromText(content)
	if len(calls) != 1 {
		t.Fatalf("got %d calls, want 1", len(calls))
	}
	if calls[0].Function.Name != "bash" {
		t.Errorf("name = %q, want bash", calls[0].Function.Name)
	}
}

func TestParseToolCallsFromText_DSMLInvoke(t *testing.T) {
	content := `<｜｜DSML｜｜tool_calls>
<｜｜DSML｜｜invoke name="read_file">
<｜｜DSML｜｜parameter name="path" string="true">Vault/Jordan Kessler - Public Footprint.md</｜｜DSML｜｜parameter>
</｜｜DSML｜｜invoke>
</｜｜DSML｜｜tool_calls>`

	calls := ParseToolCallsFromText(content)
	if len(calls) != 1 {
		t.Fatalf("got %d calls, want 1", len(calls))
	}
	if calls[0].Function.Name != "read_file" {
		t.Fatalf("name = %q, want read_file", calls[0].Function.Name)
	}
	if !strings.Contains(calls[0].Function.Arguments, "Vault/Jordan Kessler - Public Footprint.md") {
		t.Fatalf("arguments = %q, want DSML parameter value", calls[0].Function.Arguments)
	}
}

func TestParseToolCallsFromText_DSMLSelfClosingInvoke(t *testing.T) {
	content := `<｜｜DSML｜｜tool_calls>
<｜｜DSML｜｜invoke name="get_runtime_context"/>
</｜｜DSML｜｜tool_calls>`

	calls := ParseToolCallsFromText(content)
	if len(calls) != 1 {
		t.Fatalf("got %d calls, want 1", len(calls))
	}
	if calls[0].Function.Name != "get_runtime_context" {
		t.Fatalf("name = %q, want get_runtime_context", calls[0].Function.Name)
	}
	if calls[0].Function.Arguments != "{}" {
		t.Fatalf("arguments = %q, want empty JSON object", calls[0].Function.Arguments)
	}
}

func TestStripToolCallsFromText_RemovesDSMLToolCallsWithAttributes(t *testing.T) {
	content := `<｜｜DSML｜｜tool_calls name="get_runtime_context">
</｜｜DSML｜｜tool_calls>`

	stripped := StripToolCallsFromText(content)
	if stripped != "" {
		t.Fatalf("stripped content = %q, want empty string", stripped)
	}
}

func TestStripToolCallsFromText_RemovesEmbeddedJSON(t *testing.T) {
	content := `I'll count the files.
{"tool_call": {"name": "bash", "params": {"command": "find . -type f | wc -l"}}}
Then I'll answer with just the number.`

	stripped := StripToolCallsFromText(content)
	if strings.Contains(stripped, `"tool_call"`) {
		t.Fatalf("stripped content still contains tool call JSON: %q", stripped)
	}
	if stripped != "I'll count the files.\nThen I'll answer with just the number." {
		t.Fatalf("unexpected stripped content: %q", stripped)
	}
}

func TestStripToolCallsFromText_RemovesDSMLInvoke(t *testing.T) {
	content := `I'll inspect that file.
<｜｜DSML｜｜tool_calls>
<｜｜DSML｜｜invoke name="read_file">
<｜｜DSML｜｜parameter name="path" string="true">Vault/Jordan Kessler - Public Footprint.md</｜｜DSML｜｜parameter>
</｜｜DSML｜｜invoke>
</｜｜DSML｜｜tool_calls>
Then I will report what I found.`

	stripped := StripToolCallsFromText(content)
	if strings.Contains(stripped, "DSML") || strings.Contains(stripped, "invoke name") {
		t.Fatalf("stripped content still contains DSML: %q", stripped)
	}
	if stripped != "I'll inspect that file.\nThen I will report what I found." {
		t.Fatalf("unexpected stripped content: %q", stripped)
	}
}

func TestUnmarshalAnthropicResponse_ToolUse(t *testing.T) {
	data := []byte(`{
		"id": "msg_01",
		"model": "claude-3",
		"content": [
			{"type": "text", "text": "Let me check that."},
			{"type": "tool_use", "id": "toolu_01", "name": "bash", "input": {"command": "ls"}}
		],
		"stop_reason": "tool_use",
		"usage": {"input_tokens": 10, "output_tokens": 5}
	}`)

	client := &Client{provider: &Provider{Format: FormatAnthropic}}
	resp, err := client.unmarshalAnthropicResponse(data)
	if err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.Content != "Let me check that." {
		t.Errorf("content = %q", resp.Content)
	}
	if len(resp.ToolCalls) != 1 {
		t.Fatalf("got %d tool calls, want 1", len(resp.ToolCalls))
	}
	if resp.ToolCalls[0].Function.Name != "bash" {
		t.Errorf("tool name = %q, want bash", resp.ToolCalls[0].Function.Name)
	}
	if resp.ToolCalls[0].ID != "toolu_01" {
		t.Errorf("tool ID = %q, want toolu_01", resp.ToolCalls[0].ID)
	}
}

func TestUnmarshalGoogleResponse_FunctionCall(t *testing.T) {
	data := []byte(`{
		"candidates": [{
			"content": {
				"parts": [
					{"text": "I'll look that up."},
					{"functionCall": {"name": "search", "args": {"query": "roboticus"}}}
				]
			},
			"finishReason": "STOP"
		}],
		"usageMetadata": {"promptTokenCount": 10, "candidatesTokenCount": 5}
	}`)

	client := &Client{provider: &Provider{Format: FormatGoogle}}
	resp, err := client.unmarshalGoogleResponse(data)
	if err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.Content != "I'll look that up." {
		t.Errorf("content = %q", resp.Content)
	}
	if len(resp.ToolCalls) != 1 {
		t.Fatalf("got %d tool calls, want 1", len(resp.ToolCalls))
	}
	if resp.ToolCalls[0].Function.Name != "search" {
		t.Errorf("tool name = %q, want search", resp.ToolCalls[0].Function.Name)
	}
}

// A reply can carry a functionCall block before a tool_call block. The strip collected spans per
// marker, so the later-found span came first and the cursor moved backward: the text between the
// calls was written twice and the tool_call JSON stayed in the visible reply.
func TestStripToolCallsFromText_MarkersOutOfOrder(t *testing.T) {
	in := `A {"functionCall": {"name": "f", "args": {}}} B {"tool_call": {"name": "g", "arguments": {}}} C`
	got := StripToolCallsFromText(in)
	if strings.Contains(got, "functionCall") || strings.Contains(got, "tool_call") {
		t.Fatalf("tool call JSON survived the strip: %q", got)
	}
	if strings.Count(got, "B") != 1 {
		t.Fatalf("text between the calls duplicated: %q", got)
	}
	for _, want := range []string{"A", "B", "C"} {
		if !strings.Contains(got, want) {
			t.Fatalf("prose %q lost: %q", want, got)
		}
	}
}
