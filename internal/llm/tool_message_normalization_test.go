package llm

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestToolMessageNormalizationFactory_OpenAICompatible_NoTransform(t *testing.T) {
	result := NewToolMessageNormalizationFactory().NormalizeProviderMessages(ProviderMessageNormalizationInput{
		Format: FormatOpenAI,
		Messages: []Message{
			{Role: "user", Content: "hello"},
			{Role: "assistant", ToolCalls: []ToolCall{{
				ID:   "call_1",
				Type: "function",
				Function: ToolCallFunc{
					Name:      "search",
					Arguments: `{"query":"vault"}`,
				},
			}}},
			{Role: "tool", ToolCallID: "call_1", Name: "search", Content: "ok"},
		},
	})
	if result.Disposition != ToolMessageNoTransformNeeded {
		t.Fatalf("disposition = %q, want %q", result.Disposition, ToolMessageNoTransformNeeded)
	}
	if result.Fidelity != ToolMessageExact {
		t.Fatalf("fidelity = %q, want exact", result.Fidelity)
	}
}

func TestOpenAICompatibleMessageContent_PreservesContentWhenPartsLackText(t *testing.T) {
	msg := Message{
		Role:    "user",
		Content: "say hello to ashley\n[spoken via microphone; transcript above]",
		ContentParts: []ContentPart{
			{
				Type:       ContentPartAudioRef,
				Name:       "listen-utterance.wav",
				Text:       "[spoken via microphone; transcript above]",
				StorageRef: "media://voice/current-turn",
			},
		},
	}
	got, ok := openAICompatibleMessageContent(msg).([]map[string]any)
	if !ok || len(got) != 1 {
		t.Fatalf("expected 1 text part preserving msg.Content without duplicating projection, got %#v", openAICompatibleMessageContent(msg))
	}
	text, _ := got[0]["text"].(string)
	if !strings.Contains(text, "say hello to ashley") {
		t.Fatalf("user utterance was dropped from OpenAI content parts: got %q", text)
	}
}

// A camera_capture result carries the frame as a camera_frame content part. The
// Anthropic/Google provider path is text-only (client_formats.go serializes only
// content.(string)), so it CANNOT deliver the image. It must not silently collapse
// the frame to a byte-count summary the model then hallucinates a description over:
// the transcript has to tell the model the image is not visible, and the boundary
// has to record the loss as ToolMessageMediaDropped so it is reconstructable.
func TestToolMessageNormalization_Anthropic_DroppedCameraFrameIsSurfacedNotSilent(t *testing.T) {
	frame := ContentPart{
		Type:       ContentPartCameraFrame,
		Name:       "camera-frame",
		MediaType:  MediaTypeImageJPEG,
		Data:       "QUJD",
		StorageRef: EphemeralCameraStoragePrefix + "1",
	}
	result := NewToolMessageNormalizationFactory().NormalizeProviderMessages(ProviderMessageNormalizationInput{
		Format: FormatAnthropic,
		Messages: []Message{
			{Role: "user", Content: "take a photo"},
			{Role: "assistant", ToolCalls: []ToolCall{{ID: "call_1", Type: "function", Function: ToolCallFunc{Name: "camera_capture", Arguments: "{}"}}}},
			{Role: "tool", ToolCallID: "call_1", Name: "camera_capture", Content: "Captured a image/jpeg camera frame (3 bytes).", ContentParts: []ContentPart{frame}},
		},
	})
	if result.Fidelity != ToolMessageMediaDropped {
		t.Fatalf("fidelity = %q, want %q: dropping a captured frame on a text-only provider must be recorded distinctly", result.Fidelity, ToolMessageMediaDropped)
	}
	var toolMsg map[string]any
	for _, m := range result.Messages {
		if content, _ := m["content"].(string); strings.Contains(content, "camera_capture") {
			toolMsg = m
		}
	}
	if toolMsg == nil {
		t.Fatal("no normalized message carried the camera_capture tool result")
	}
	content, _ := toolMsg["content"].(string)
	if !strings.Contains(strings.ToLower(content), "not visible to you") {
		t.Fatalf("transcript must tell the model the captured image is not visible so it does not describe it; got %q", content)
	}
}

// A batch that drops a camera frame and then makes a further tool call must keep the
// media_dropped signal: the boundary records the strongest downgrade seen so a later
// assistant tool-call (a mere "repaired" transcript rewrite) cannot clobber the fact
// that a frame was already lost from the transcript. Any RCA keyed on the top-level
// Fidelity would otherwise wrongly conclude no media was lost.
func TestToolMessageNormalization_Anthropic_MediaDroppedNotClobberedByLaterToolCall(t *testing.T) {
	frame := ContentPart{
		Type:       ContentPartCameraFrame,
		Name:       "camera-frame",
		MediaType:  MediaTypeImageJPEG,
		Data:       "QUJD",
		StorageRef: EphemeralCameraStoragePrefix + "1",
	}
	result := NewToolMessageNormalizationFactory().NormalizeProviderMessages(ProviderMessageNormalizationInput{
		Format: FormatAnthropic,
		Messages: []Message{
			{Role: "user", Content: "take a photo then search"},
			{Role: "assistant", ToolCalls: []ToolCall{{ID: "call_1", Type: "function", Function: ToolCallFunc{Name: "camera_capture", Arguments: "{}"}}}},
			{Role: "tool", ToolCallID: "call_1", Name: "camera_capture", Content: "Captured a image/jpeg camera frame (3 bytes).", ContentParts: []ContentPart{frame}},
			{Role: "assistant", ToolCalls: []ToolCall{{ID: "call_2", Type: "function", Function: ToolCallFunc{Name: "search", Arguments: "{}"}}}},
			{Role: "tool", ToolCallID: "call_2", Name: "search", Content: "a plain text result"},
		},
	})
	if result.Fidelity != ToolMessageMediaDropped {
		t.Fatalf("fidelity = %q, want %q: a later tool call must not clobber an already-recorded dropped frame", result.Fidelity, ToolMessageMediaDropped)
	}
}

func TestToolMessageNormalizationFactory_OpenAICompatible_PreservesReasoningContent(t *testing.T) {
	result := NewToolMessageNormalizationFactory().NormalizeProviderMessages(ProviderMessageNormalizationInput{
		Format: FormatOpenAI,
		Messages: []Message{
			{Role: "user", Content: "hello"},
			{
				Role:             "assistant",
				ReasoningContent: "thinking-mode continuation",
				ToolCalls: []ToolCall{{
					ID:   "call_1",
					Type: "function",
					Function: ToolCallFunc{
						Name:      "search",
						Arguments: `{"query":"vault"}`,
					},
				}},
			},
			{Role: "tool", ToolCallID: "call_1", Name: "search", Content: "ok"},
		},
	})
	if result.Disposition != ToolMessageNoTransformNeeded {
		t.Fatalf("disposition = %q, want %q", result.Disposition, ToolMessageNoTransformNeeded)
	}
	assistant := result.Messages[1]
	if assistant["reasoning_content"] != "thinking-mode continuation" {
		t.Fatalf("reasoning_content = %v", assistant["reasoning_content"])
	}
	if assistant["content"] != "" {
		t.Fatalf("content = %v, want empty string", assistant["content"])
	}
}

func TestToolMessageNormalizationFactory_OpenAICompatible_DowngradesUnpairedAssistantToolCalls(t *testing.T) {
	result := NewToolMessageNormalizationFactory().NormalizeProviderMessages(ProviderMessageNormalizationInput{
		Format: FormatOpenAI,
		Messages: []Message{
			{Role: "user", Content: "find it"},
			{
				Role:             "assistant",
				ReasoningContent: "current thinking state",
				ToolCalls: []ToolCall{{
					ID:   "call_unpaired",
					Type: "function",
					Function: ToolCallFunc{
						Name:      "search",
						Arguments: `{"query":"vault"}`,
					},
				}},
			},
			{Role: "assistant", Content: "fallback answer"},
		},
	})
	if result.Disposition != ToolMessageQualifiedTransform {
		t.Fatalf("disposition = %q, want %q", result.Disposition, ToolMessageQualifiedTransform)
	}
	if result.Fidelity != ToolMessageRepaired {
		t.Fatalf("fidelity = %q, want repaired", result.Fidelity)
	}
	assistant := result.Messages[1]
	if _, ok := assistant["tool_calls"]; ok {
		t.Fatalf("unpaired assistant tool_calls should be downgraded: %v", assistant)
	}
	if _, ok := assistant["reasoning_content"]; ok {
		t.Fatalf("downgraded assistant should not keep provider reasoning protocol fields: %v", assistant)
	}
	if got := assistant["content"].(string); !strings.Contains(got, "Assistant requested tool search") {
		t.Fatalf("downgraded assistant content = %q", got)
	}
}

func TestToolMessageNormalizationFactory_OpenAICompatible_DowngradesPartialToolCallPair(t *testing.T) {
	result := NewToolMessageNormalizationFactory().NormalizeProviderMessages(ProviderMessageNormalizationInput{
		Format: FormatOpenAI,
		Messages: []Message{
			{Role: "user", Content: "find it"},
			{
				Role: "assistant",
				ToolCalls: []ToolCall{
					{
						ID:       "call_a",
						Type:     "function",
						Function: ToolCallFunc{Name: "list_directory", Arguments: `{"path":"."}`},
					},
					{
						ID:       "call_b",
						Type:     "function",
						Function: ToolCallFunc{Name: "read_file", Arguments: `{"path":"note.md"}`},
					},
				},
			},
			{Role: "tool", ToolCallID: "call_a", Name: "list_directory", Content: "note.md"},
			{Role: "assistant", Content: "continuing after partial evidence"},
		},
	})
	if result.Disposition != ToolMessageQualifiedTransform {
		t.Fatalf("disposition = %q, want %q", result.Disposition, ToolMessageQualifiedTransform)
	}
	assistant := result.Messages[1]
	if _, ok := assistant["tool_calls"]; ok {
		t.Fatalf("partial assistant tool_calls should be downgraded: %v", assistant)
	}
	// The downgraded call and its result share one assistant transcript.
	tool := result.Messages[1]
	if tool["role"] != "assistant" {
		t.Fatalf("partial tool result role = %v, want assistant transcript", tool["role"])
	}
	if _, ok := tool["tool_call_id"]; ok {
		t.Fatalf("partial tool_call_id should not be replayed: %v", tool)
	}
	if got := tool["content"].(string); !strings.Contains(got, "Tool result from list_directory") {
		t.Fatalf("partial tool result content = %q", got)
	}
}

func TestToolMessageNormalizationFactory_OpenAICompatible_DowngradesStructuredHistoryWhenToolsDisabled(t *testing.T) {
	result := NewToolMessageNormalizationFactory().NormalizeProviderMessages(ProviderMessageNormalizationInput{
		Format:                       FormatOpenAI,
		DisableStructuredToolHistory: true,
		Messages: []Message{
			{Role: "user", Content: "review the repo"},
			{Role: "assistant", ToolCalls: []ToolCall{{
				ID:       "call_1",
				Type:     "function",
				Function: ToolCallFunc{Name: "list_directory", Arguments: `{"path":"."}`},
			}}},
			{Role: "tool", ToolCallID: "call_1", Name: "list_directory", Content: "ARCHITECTURE.md"},
		},
	})
	if result.Disposition != ToolMessageQualifiedTransform {
		t.Fatalf("disposition = %q, want %q", result.Disposition, ToolMessageQualifiedTransform)
	}
	for i, msg := range result.Messages {
		if _, ok := msg["tool_calls"]; ok {
			t.Fatalf("message[%d] leaked tool_calls: %v", i, msg)
		}
		if _, ok := msg["tool_call_id"]; ok {
			t.Fatalf("message[%d] leaked tool_call_id: %v", i, msg)
		}
		if msg["role"] == "tool" {
			t.Fatalf("message[%d] leaked role=tool: %v", i, msg)
		}
	}
}

func TestToolMessageNormalizationFactory_OpenAICompatible_DowngradesOrphanToolResult(t *testing.T) {
	result := NewToolMessageNormalizationFactory().NormalizeProviderMessages(ProviderMessageNormalizationInput{
		Format: FormatOpenAI,
		Messages: []Message{
			{Role: "user", Content: "find it"},
			{Role: "tool", ToolCallID: "call_orphan", Name: "search", Content: "orphan result"},
		},
	})
	if result.Disposition != ToolMessageQualifiedTransform {
		t.Fatalf("disposition = %q, want %q", result.Disposition, ToolMessageQualifiedTransform)
	}
	tool := result.Messages[1]
	if tool["role"] != "assistant" {
		t.Fatalf("orphan tool result role = %v, want assistant transcript", tool["role"])
	}
	if _, ok := tool["tool_call_id"]; ok {
		t.Fatalf("orphan tool_call_id should not be replayed: %v", tool)
	}
	if got := tool["content"].(string); !strings.Contains(got, "Tool result from search") {
		t.Fatalf("orphan tool result content = %q", got)
	}
}

func TestToolMessageNormalizationFactory_AllProviderFormats_DowngradeMalformedToolHistory(t *testing.T) {
	for _, format := range ValidAPIFormats() {
		t.Run(string(format), func(t *testing.T) {
			result := NewToolMessageNormalizationFactory().NormalizeProviderMessages(ProviderMessageNormalizationInput{
				Format: format,
				Messages: []Message{
					{Role: "user", Content: "review scheduled work"},
					{
						Role: "assistant",
						ToolCalls: []ToolCall{
							{
								ID:       "glob_files:2",
								Type:     "function",
								Function: ToolCallFunc{Name: "glob_files", Arguments: `{"pattern":"**/*.md"}`},
							},
							{
								ID:       "glob_files:3",
								Type:     "function",
								Function: ToolCallFunc{Name: "glob_files", Arguments: `{"pattern":"**/*.toml"}`},
							},
						},
					},
					{Role: "tool", ToolCallID: "glob_files:2", Name: "glob_files", Content: "README.md"},
					{Role: "assistant", Content: "continuing after partial evidence"},
					{Role: "tool", ToolCallID: "glob_files:6", Name: "glob_files", Content: "orphaned late result"},
					{Role: "tool", Name: "glob_files", Content: "anonymous orphaned result"},
				},
			})
			if result.Disposition != ToolMessageQualifiedTransform {
				t.Fatalf("disposition = %q, want %q", result.Disposition, ToolMessageQualifiedTransform)
			}
			if result.Fidelity != ToolMessageRepaired {
				t.Fatalf("fidelity = %q, want %q", result.Fidelity, ToolMessageRepaired)
			}
			for i, msg := range result.Messages {
				if _, ok := msg["tool_calls"]; ok {
					t.Fatalf("message[%d] leaked tool_calls for %s: %v", i, format, msg)
				}
				if _, ok := msg["tool_call_id"]; ok {
					t.Fatalf("message[%d] leaked tool_call_id for %s: %v", i, format, msg)
				}
				if msg["role"] == "tool" {
					t.Fatalf("message[%d] leaked role=tool for %s: %v", i, format, msg)
				}
			}
		})
	}
}

func TestToolMessageNormalizationFactory_OpenAICompatible_DowngradesToolReplayMissingRequiredReasoningContent(t *testing.T) {
	result := NewToolMessageNormalizationFactory().NormalizeProviderMessages(ProviderMessageNormalizationInput{
		Format: FormatOpenAI,
		Behavior: ProviderBehavior{
			RequireReasoningContentForToolCalls: true,
		},
		Messages: []Message{
			{Role: "user", Content: "find it"},
			{
				Role: "assistant",
				ToolCalls: []ToolCall{{
					ID:   "call_old",
					Type: "function",
					Function: ToolCallFunc{
						Name:      "search",
						Arguments: `{"query":"vault"}`,
					},
				}},
			},
			{Role: "tool", ToolCallID: "call_old", Name: "search", Content: "found vault entry"},
			{
				Role:             "assistant",
				ReasoningContent: "current thinking state",
				ToolCalls: []ToolCall{{
					ID:   "call_current",
					Type: "function",
					Function: ToolCallFunc{
						Name:      "read_file",
						Arguments: `{"path":"note.md"}`,
					},
				}},
			},
		},
	})
	if result.Disposition != ToolMessageQualifiedTransform {
		t.Fatalf("disposition = %q, want %q", result.Disposition, ToolMessageQualifiedTransform)
	}
	if result.Fidelity != ToolMessageRepaired {
		t.Fatalf("fidelity = %q, want repaired", result.Fidelity)
	}

	oldAssistant := result.Messages[1]
	if _, ok := oldAssistant["tool_calls"]; ok {
		t.Fatalf("historical assistant tool_calls should have been downgraded: %v", oldAssistant)
	}
	if got := oldAssistant["content"].(string); !strings.Contains(got, "Assistant requested tool search") {
		t.Fatalf("historical assistant content = %q", got)
	}

	// Every downgraded item in the span merges into one assistant transcript, so a request
	// never ends in two or more assistant messages (llama.cpp rejects that).
	if len(result.Messages) != 2 {
		t.Fatalf("got %d messages, want user + one transcript: %v", len(result.Messages), result.Messages)
	}
	oldTool := result.Messages[1]
	if oldTool["role"] != "assistant" {
		t.Fatalf("historical tool role = %v, want assistant transcript", oldTool["role"])
	}
	if _, ok := oldTool["tool_call_id"]; ok {
		t.Fatalf("historical tool_call_id should not be replayed: %v", oldTool)
	}
	if got := oldTool["content"].(string); !strings.Contains(got, "Tool result from search") {
		t.Fatalf("historical tool content = %q", got)
	}

	currentAssistant := result.Messages[1]
	if _, ok := currentAssistant["tool_calls"]; ok {
		t.Fatalf("unpaired current assistant tool_calls should be downgraded: %v", currentAssistant)
	}
	if _, ok := currentAssistant["reasoning_content"]; ok {
		t.Fatalf("downgraded current assistant should not keep reasoning_content: %v", currentAssistant)
	}
	if got := currentAssistant["content"].(string); !strings.Contains(got, "Assistant requested tool read_file") {
		t.Fatalf("current assistant content = %q", got)
	}
}

func TestToolMessageNormalizationFactory_Ollama_RewritesToolMessages(t *testing.T) {
	result := NewToolMessageNormalizationFactory().NormalizeProviderMessages(ProviderMessageNormalizationInput{
		Format: FormatOllama,
		Messages: []Message{
			{Role: "user", Content: "Write the note."},
			{Role: "assistant", ToolCalls: []ToolCall{{
				ID:   "call_1",
				Type: "function",
				Function: ToolCallFunc{
					Name:      "obsidian_write",
					Arguments: `{"path":"note.md","content":"# Note"}`,
				},
			}}},
			{Role: "tool", ToolCallID: "call_1", Name: "obsidian_write", Content: "wrote 7 bytes"},
		},
	})
	if result.Disposition != ToolMessageQualifiedTransform {
		t.Fatalf("disposition = %q, want %q", result.Disposition, ToolMessageQualifiedTransform)
	}
	if result.Fidelity != ToolMessageRepaired {
		t.Fatalf("fidelity = %q, want repaired", result.Fidelity)
	}
	if result.Transformer != "ollama_tool_messages" {
		t.Fatalf("transformer = %q", result.Transformer)
	}
	if len(result.Messages) != 3 {
		t.Fatalf("messages = %d, want 3", len(result.Messages))
	}
	assistant := result.Messages[1]
	toolCalls, ok := assistant["tool_calls"].([]map[string]any)
	if !ok {
		raw, ok := assistant["tool_calls"].([]any)
		if !ok || len(raw) != 1 {
			t.Fatalf("assistant tool_calls = %T %v", assistant["tool_calls"], assistant["tool_calls"])
		}
		var cast bool
		toolCalls = make([]map[string]any, 0, len(raw))
		for _, item := range raw {
			var m map[string]any
			m, cast = item.(map[string]any)
			if !cast {
				t.Fatalf("tool call item = %T", item)
			}
			toolCalls = append(toolCalls, m)
		}
	}
	function := toolCalls[0]["function"].(map[string]any)
	// FormatOllama targets the OpenAI-compatible /v1/chat/completions endpoint
	// (client_url.go), which requires function.arguments as a JSON STRING.
	args, ok := function["arguments"].(string)
	if !ok {
		t.Fatalf("ollama arguments = %T, want string", function["arguments"])
	}
	if !strings.Contains(args, `"path"`) || !strings.Contains(args, "note.md") {
		t.Fatalf("ollama arguments string = %q, want serialized object payload", args)
	}
	tool := result.Messages[2]
	// FormatOllama targets /v1/chat/completions, whose tool-result message shape
	// is tool_call_id + name, not the ollama-native tool_name field.
	if tool["tool_call_id"] == "" || tool["tool_call_id"] == nil {
		t.Fatalf("tool_call_id missing on ollama tool result: %v", tool)
	}
	if tool["name"] != "obsidian_write" {
		t.Fatalf("name = %v, want obsidian_write", tool["name"])
	}
	if _, exists := tool["tool_name"]; exists {
		t.Fatalf("native tool_name must not be present for the OpenAI-compatible endpoint: %v", tool)
	}
}

func TestToolMessageNormalizationFactory_Ollama_DowngradesUnpairedAssistantToolCalls(t *testing.T) {
	result := NewToolMessageNormalizationFactory().NormalizeProviderMessages(ProviderMessageNormalizationInput{
		Format: FormatOllama,
		Messages: []Message{
			{Role: "user", Content: "find it"},
			{Role: "assistant", ToolCalls: []ToolCall{{
				ID:   "call_unpaired",
				Type: "function",
				Function: ToolCallFunc{
					Name:      "search",
					Arguments: `{"query":"vault"}`,
				},
			}}},
			{Role: "assistant", Content: "fallback answer"},
		},
	})
	if result.Disposition != ToolMessageQualifiedTransform {
		t.Fatalf("disposition = %q, want %q", result.Disposition, ToolMessageQualifiedTransform)
	}
	assistant := result.Messages[1]
	if _, ok := assistant["tool_calls"]; ok {
		t.Fatalf("unpaired ollama assistant tool_calls should be downgraded: %v", assistant)
	}
	if got := assistant["content"].(string); !strings.Contains(got, "Assistant requested tool search") {
		t.Fatalf("downgraded assistant content = %q", got)
	}
}

func TestToolMessageNormalizationFactory_Ollama_DowngradesOrphanToolResult(t *testing.T) {
	result := NewToolMessageNormalizationFactory().NormalizeProviderMessages(ProviderMessageNormalizationInput{
		Format: FormatOllama,
		Messages: []Message{
			{Role: "user", Content: "find it"},
			{Role: "tool", ToolCallID: "call_orphan", Name: "search", Content: "orphan result"},
		},
	})
	if result.Disposition != ToolMessageQualifiedTransform {
		t.Fatalf("disposition = %q, want %q", result.Disposition, ToolMessageQualifiedTransform)
	}
	tool := result.Messages[1]
	if tool["role"] != "assistant" {
		t.Fatalf("orphan ollama tool result role = %v, want assistant transcript", tool["role"])
	}
	if _, ok := tool["tool_name"]; ok {
		t.Fatalf("orphan ollama tool_name should not be replayed: %v", tool)
	}
	if got := tool["content"].(string); !strings.Contains(got, "Tool result from search") {
		t.Fatalf("orphan tool result content = %q", got)
	}
}

func TestMarshalOpenAICompatibleWithMessages_RoundTripJSON(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatOllama}}
	msgs := []map[string]any{
		{"role": "user", "content": "hello"},
		{"role": "tool", "tool_name": "search", "content": "ok"},
	}
	data, err := c.marshalOpenAICompatibleWithMessages(&Request{Model: "gemma4"}, msgs)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if raw["model"] != "gemma4" {
		t.Fatalf("model = %v", raw["model"])
	}
}
