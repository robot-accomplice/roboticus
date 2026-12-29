// Code organization: test file split by responsibility (~500-line cap).
package llm

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

// Regression: assistant messages with tool_calls must serialize "content" as empty string,
// not omit the field (which Go's omitempty does for empty strings).
// Before fix: providers rejected the second ReAct turn because tool_call_id couldn't
// correlate to the previous assistant message (malformed serialization).

func TestMarshalOpenAI_AssistantToolCallsContentPresent(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatOpenAI}}
	req := &Request{
		Model: "gpt-4",
		Tools: []ToolDef{{
			Type:     "function",
			Function: ToolFuncDef{Name: "search_memories", Parameters: json.RawMessage(`{"type":"object"}`)},
		}},
		Messages: []Message{
			{Role: "user", Content: "search for example"},
			{Role: "assistant", Content: "", ToolCalls: []ToolCall{
				{ID: "call_123", Type: "function", Function: ToolCallFunc{Name: "search_memories", Arguments: `{"query":"example"}`}},
			}},
			{Role: "tool", Content: `{"results": []}`, ToolCallID: "call_123", Name: "search_memories"},
		},
	}
	data, err := c.marshalRequest(req)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	msgs := raw["messages"].([]any)
	if len(msgs) != 3 {
		t.Fatalf("message count = %d, want 3", len(msgs))
	}

	// Assistant message must have "content" field present (not omitted).
	assistantMsg := msgs[1].(map[string]any)
	if _, hasContent := assistantMsg["content"]; !hasContent {
		t.Error("assistant message with tool_calls must include 'content' field — regression: was omitted by omitempty")
	}
	// Content should be empty string, not null.
	content := assistantMsg["content"]
	if content != "" {
		t.Errorf("assistant content should be empty string, got %v", content)
	}

	// Must have tool_calls.
	if _, hasTC := assistantMsg["tool_calls"]; !hasTC {
		t.Error("assistant message should have tool_calls")
	}

	// Tool result message must have tool_call_id.
	toolMsg := msgs[2].(map[string]any)
	// Correlation, not a literal: tool-call ids are conformed to 9-char alphanumeric at the provider
	// boundary because Mistral's chat template rejects other shapes. The property that matters is
	// that the tool result still points at the call it answers.
	calls, _ := assistantMsg["tool_calls"].([]any)
	if len(calls) == 0 {
		t.Fatal("assistant message carries no tool_calls")
	}
	wantID, _ := calls[0].(map[string]any)["id"].(string)
	if wantID == "" {
		t.Fatal("assistant tool_call has no id")
	}
	if toolMsg["tool_call_id"] != wantID {
		t.Errorf("tool_call_id = %v, want it to match the assistant call id %q", toolMsg["tool_call_id"], wantID)
	}
}

func TestMarshalOpenAI_AssistantToolCallsPreservesReasoningContent(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatOpenAI}}
	req := &Request{
		Model: "deepseek-v4-pro",
		Tools: []ToolDef{{
			Type:     "function",
			Function: ToolFuncDef{Name: "search", Parameters: json.RawMessage(`{"type":"object"}`)},
		}},
		Messages: []Message{
			{Role: "user", Content: "look this up"},
			{
				Role:             "assistant",
				Content:          "",
				ReasoningContent: "I need the tool result before finalizing.",
				ToolCalls: []ToolCall{{
					ID: "call_1", Type: "function",
					Function: ToolCallFunc{Name: "search", Arguments: `{"query":"metacritic"}`},
				}},
			},
			{Role: "tool", ToolCallID: "call_1", Name: "search", Content: "result"},
		},
	}

	data, err := c.marshalRequest(req)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	msgs := raw["messages"].([]any)
	assistantMsg := msgs[1].(map[string]any)
	if assistantMsg["reasoning_content"] != "I need the tool result before finalizing." {
		t.Fatalf("reasoning_content = %v", assistantMsg["reasoning_content"])
	}
	if assistantMsg["content"] != "" {
		t.Fatalf("assistant content = %v, want empty string", assistantMsg["content"])
	}
}

func TestMarshalOpenAI_LocalProviderStripsReasoningContent(t *testing.T) {
	makeReq := func(model string) *Request {
		return &Request{
			Model: model,
			Tools: []ToolDef{{
				Type:     "function",
				Function: ToolFuncDef{Name: "search", Parameters: json.RawMessage(`{"type":"object"}`)},
			}},
			Messages: []Message{
				{Role: "user", Content: "look this up"},
				{
					Role:             "assistant",
					Content:          "",
					ReasoningContent: "long prior chain-of-thought that should not be re-tokenized locally",
					ToolCalls: []ToolCall{{
						ID: "call_1", Type: "function",
						Function: ToolCallFunc{Name: "search", Arguments: `{"query":"test"}`},
					}},
				},
				{Role: "tool", ToolCallID: "call_1", Name: "search", Content: "result"},
			},
		}
	}

	// Local provider without RequireReasoningContentForToolCalls strips reasoning_content.
	localClient := &Client{provider: &Provider{Format: FormatOpenAI, IsLocal: true}}
	data, err := localClient.marshalRequest(makeReq("gemma-4-26B-A4B-it"))
	if err != nil {
		t.Fatalf("marshal local: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("unmarshal local: %v", err)
	}
	assistantMsg := raw["messages"].([]any)[1].(map[string]any)
	if _, has := assistantMsg["reasoning_content"]; has {
		t.Fatalf("local provider must strip reasoning_content, got %v", assistantMsg["reasoning_content"])
	}

	// Local provider with RequireReasoningContentForToolCalls preserves it.
	localReqClient := &Client{provider: &Provider{
		Format:  FormatOpenAI,
		IsLocal: true,
		Behavior: ProviderBehavior{
			RequireReasoningContentForToolCalls: true,
		},
	}}
	dataDS, err := localReqClient.marshalRequest(makeReq("deepseek-reasoner"))
	if err != nil {
		t.Fatalf("marshal local deepseek: %v", err)
	}
	var rawDS map[string]any
	if err := json.Unmarshal(dataDS, &rawDS); err != nil {
		t.Fatalf("unmarshal local deepseek: %v", err)
	}
	assistantMsgDS := rawDS["messages"].([]any)[1].(map[string]any)
	if assistantMsgDS["reasoning_content"] == nil {
		t.Fatalf("provider requiring reasoning_content for tool calls must preserve it")
	}
}

func TestPrepareRequest_OpenAICompatibleDowngradesStructuredToolHistoryWhenNoToolsSelected(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatOpenAI}}
	req := &Request{
		Model: "deepseek-v4-flash",
		Messages: []Message{
			{Role: "user", Content: "review the repository"},
			{
				Role:    "assistant",
				Content: "",
				ToolCalls: []ToolCall{{
					ID: "call_1", Type: "function",
					Function: ToolCallFunc{Name: "list_directory", Arguments: `{"path":"."}`},
				}},
			},
			{Role: "tool", ToolCallID: "call_1", Name: "list_directory", Content: "ARCHITECTURE.md"},
			{Role: "system", Content: "Your previous response was rejected by the empty_response guard: empty response. Please revise."},
		},
	}

	prepared, err := c.prepareRequest(req, false)
	if err != nil {
		t.Fatalf("prepareRequest: %v", err)
	}
	if prepared.messageNormalization.Fidelity != ToolMessageRepaired {
		t.Fatalf("normalization fidelity = %q, want repaired", prepared.messageNormalization.Fidelity)
	}
	body := string(prepared.body)
	if strings.Contains(body, `"tool_calls"`) {
		t.Fatalf("tool_calls reached no-tool provider payload: %s", body)
	}
	if strings.Contains(body, `"tool_call_id"`) {
		t.Fatalf("tool_call_id reached no-tool provider payload: %s", body)
	}
	var raw map[string]any
	if err := json.Unmarshal(prepared.body, &raw); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	msgs := raw["messages"].([]any)
	// The call and its result are one assistant transcript: separate assistant messages in a
	// row are rejected by llama.cpp when they end the request.
	span := msgs[1].(map[string]any)
	if span["role"] != "assistant" {
		t.Fatalf("tool-call span should be assistant transcript: %v", span)
	}
	got := span["content"].(string)
	if !strings.Contains(got, "Assistant requested tool list_directory") || !strings.Contains(got, "Tool result from list_directory: ARCHITECTURE.md") {
		t.Fatalf("transcript must keep the call and the result: %q", got)
	}
	if msgs[2].(map[string]any)["role"] != "system" {
		t.Fatalf("the guard message must follow the transcript unchanged: %v", msgs[2])
	}
}

func TestMarshalOpenAI_ProviderProfileDowngradesHistoricalToolReplayMissingReasoningContent(t *testing.T) {
	c := &Client{provider: &Provider{
		Format: FormatOpenAI,
		Behavior: ProviderBehavior{
			RequireReasoningContentForToolCalls: true,
		},
	}}
	req := &Request{
		Model: "deepseek-v4-flash",
		Messages: []Message{
			{Role: "user", Content: "look this up"},
			{
				Role: "assistant",
				ToolCalls: []ToolCall{{
					ID: "call_old", Type: "function",
					Function: ToolCallFunc{Name: "search", Arguments: `{"query":"metacritic"}`},
				}},
			},
			{Role: "tool", ToolCallID: "call_old", Name: "search", Content: "result"},
			{
				Role:             "assistant",
				ReasoningContent: "I need the current tool result.",
				ToolCalls: []ToolCall{{
					ID: "call_current", Type: "function",
					Function: ToolCallFunc{Name: "read_file", Arguments: `{"path":"note.md"}`},
				}},
			},
		},
	}

	data, err := c.marshalRequest(req)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	msgs := raw["messages"].([]any)
	// The old call, its result, and the unpaired current call are all downgraded. They are one
	// assistant transcript, not three assistant messages in a row.
	if len(msgs) != 2 {
		t.Fatalf("got %d messages, want user + one transcript: %v", len(msgs), msgs)
	}
	currentAssistant := msgs[1].(map[string]any)
	if got := currentAssistant["content"].(string); !strings.Contains(got, "Assistant requested tool search") || !strings.Contains(got, "Tool result from search: result") {
		t.Fatalf("transcript must keep the historical call and result: %q", got)
	}
	if _, hasReasoning := currentAssistant["reasoning_content"]; hasReasoning {
		t.Fatalf("unpaired current assistant should not keep reasoning_content: %v", currentAssistant)
	}
	if _, hasToolCalls := currentAssistant["tool_calls"]; hasToolCalls {
		t.Fatalf("unpaired current assistant should not keep structured tool_calls: %v", currentAssistant)
	}
	if got := currentAssistant["content"].(string); !strings.Contains(got, "Assistant requested tool read_file") {
		t.Fatalf("current assistant content = %q", got)
	}
}

func TestPrepareRequest_ProviderProfileDowngradesMissingReasoningContentBeforeDispatch(t *testing.T) {
	c := &Client{provider: &Provider{
		Format: FormatOpenAI,
		Behavior: ProviderBehavior{
			RequireReasoningContentForToolCalls: true,
		},
	}}
	req := &Request{
		Model: "deepseek-v4-flash",
		Messages: []Message{
			{Role: "user", Content: "look this up"},
			{
				Role: "assistant",
				ToolCalls: []ToolCall{{
					ID: "call_missing_reasoning", Type: "function",
					Function: ToolCallFunc{Name: "search", Arguments: `{"query":"metacritic"}`},
				}},
			},
			{Role: "tool", ToolCallID: "call_missing_reasoning", Name: "search", Content: "result"},
		},
	}

	prepared, err := c.prepareRequest(req, false)
	if err != nil {
		t.Fatalf("prepareRequest: %v", err)
	}
	if prepared.messageNormalization.Fidelity != ToolMessageRepaired {
		t.Fatalf("normalization fidelity = %q, want repaired", prepared.messageNormalization.Fidelity)
	}

	var raw map[string]any
	if err := json.Unmarshal(prepared.body, &raw); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	msgs := raw["messages"].([]any)
	// user + one assistant transcript that holds the call and its result.
	if len(msgs) != 2 {
		t.Fatalf("message count = %d, want 2", len(msgs))
	}
	for _, item := range msgs {
		msg := item.(map[string]any)
		if msg["role"] == "tool" {
			t.Fatalf("missing-reasoning tool result should be downgraded before dispatch: %v", msg)
		}
		if _, hasToolCalls := msg["tool_calls"]; hasToolCalls {
			t.Fatalf("missing-reasoning assistant tool_calls should be downgraded before dispatch: %v", msg)
		}
		if _, hasReasoning := msg["reasoning_content"]; hasReasoning {
			t.Fatalf("downgraded transcript should not synthesize reasoning_content: %v", msg)
		}
	}
}

func TestPrepareRequest_OpenAICompatibleDowngradesExactGlobFilesOrphanSpanBeforeDispatch(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatOpenAI}}
	req := &Request{
		Model: "kimi-k2.6",
		Messages: []Message{
			{Role: "user", Content: "review your memories and take a proactive action"},
			{
				Role: "assistant",
				ToolCalls: []ToolCall{
					{ID: "glob_files:2", Type: "function", Function: ToolCallFunc{Name: "glob_files", Arguments: `{"pattern":"Vault/**/*.md"}`}},
					{ID: "glob_files:3", Type: "function", Function: ToolCallFunc{Name: "glob_files", Arguments: `{"pattern":"Projects/**/*.md"}`}},
					{ID: "glob_files:4", Type: "function", Function: ToolCallFunc{Name: "glob_files", Arguments: `{"pattern":"Research/**/*.md"}`}},
					{ID: "glob_files:5", Type: "function", Function: ToolCallFunc{Name: "glob_files", Arguments: `{"pattern":"Reports/**/*.md"}`}},
					{ID: "glob_files:6", Type: "function", Function: ToolCallFunc{Name: "glob_files", Arguments: `{"pattern":"Content/**/*.md"}`}},
				},
			},
			{Role: "assistant", Content: "I have filenames but not contents."},
		},
	}

	prepared, err := c.prepareRequest(req, false)
	if err != nil {
		t.Fatalf("prepareRequest: %v", err)
	}
	if prepared.messageNormalization.Fidelity != ToolMessageRepaired {
		t.Fatalf("normalization fidelity = %q, want repaired", prepared.messageNormalization.Fidelity)
	}

	var raw map[string]any
	if err := json.Unmarshal(prepared.body, &raw); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	body := string(prepared.body)
	if strings.Contains(body, `"tool_calls"`) {
		t.Fatalf("orphaned glob_files tool_calls reached provider payload: %s", body)
	}
	if strings.Contains(body, `"tool_call_id"`) {
		t.Fatalf("orphaned glob_files tool_call_id reached provider payload: %s", body)
	}
	msgs := raw["messages"].([]any)
	orphanSpan := msgs[1].(map[string]any)
	if orphanSpan["role"] != "assistant" {
		t.Fatalf("orphan span role = %v, want assistant transcript", orphanSpan["role"])
	}
	if got := orphanSpan["content"].(string); !strings.Contains(got, "Assistant requested tool glob_files") {
		t.Fatalf("orphan span content = %q", got)
	}
	if got := strings.Count(orphanSpan["content"].(string), "Assistant requested tool glob_files"); got != 5 {
		t.Fatalf("downgraded transcript tool request count = %d, want 5: %q", got, orphanSpan["content"])
	}
}

func TestMarshalOpenAI_OrphanToolResultDowngradedBeforeDispatch(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatOpenAI}}
	req := &Request{
		Model: "gpt-4",
		Messages: []Message{
			{Role: "tool", Content: "result data", ToolCallID: "call_abc", Name: "recall_memory"},
		},
	}
	data, err := c.marshalRequest(req)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	var raw map[string]any
	_ = json.Unmarshal(data, &raw)
	msgs := raw["messages"].([]any)
	toolMsg := msgs[0].(map[string]any)

	if toolMsg["role"] != "assistant" {
		t.Errorf("role = %v", toolMsg["role"])
	}
	if _, hasToolCallID := toolMsg["tool_call_id"]; hasToolCallID {
		t.Errorf("tool_call_id = %v", toolMsg["tool_call_id"])
	}
	if got := toolMsg["content"].(string); !strings.Contains(got, "Tool result from recall_memory: result data") {
		t.Errorf("content = %v", toolMsg["content"])
	}
	if _, hasName := toolMsg["name"]; hasName {
		t.Errorf("name = %v", toolMsg["name"])
	}
}

func TestUnmarshalResponse_StripsParsedToolCallJSONFromContent(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatOpenAI}}
	body := strings.NewReader(`{
		"id":"resp_1",
		"model":"gpt-4",
		"choices":[{
			"message":{
				"role":"assistant",
				"content":"I'll count the files.\n{\"tool_call\": {\"name\": \"bash\", \"params\": {\"command\": \"find . -type f | wc -l\"}}}\nThen I'll answer with just the number."
			},
			"finish_reason":"stop"
		}],
		"usage":{"prompt_tokens":10,"completion_tokens":5}
	}`)

	resp, err := c.unmarshalResponse(body, "")
	if err != nil {
		t.Fatalf("unmarshalResponse: %v", err)
	}
	if len(resp.ToolCalls) != 1 {
		t.Fatalf("got %d tool calls, want 1", len(resp.ToolCalls))
	}
	if strings.Contains(resp.Content, `"tool_call"`) {
		t.Fatalf("content still contains tool call JSON: %q", resp.Content)
	}
	if resp.Content != "I'll count the files.\nThen I'll answer with just the number." {
		t.Fatalf("unexpected content: %q", resp.Content)
	}
}

func TestParseErrorResponse_401(t *testing.T) {
	c := &Client{provider: &Provider{Name: "test"}}
	resp := &http.Response{
		StatusCode: 401,
		Body:       io.NopCloser(strings.NewReader("unauthorized")),
	}
	err := c.parseErrorResponse(resp)
	if err == nil {
		t.Fatal("should return error")
	}
}
