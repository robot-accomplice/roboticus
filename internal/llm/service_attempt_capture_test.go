package llm

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"roboticus/internal/core"
)

// KOP-380 capture defects. The per-turn request_messages_json summary field was set by the pipeline
// from session.Messages() BEFORE context assembly, and only on the non-stream path. So the record
// held neither the system/memory blocks the model saw nor anything at all for a streamed turn.
// A loyd KV-cache-miss RCA (2026-11-18) could not show from recorded state which prefix changed.
// The capture now happens at the one place both paths share: the attempt start, from the request
// actually sent. The attempt event also names the tools in wire order, because the Qwen template
// renders tools first and a changed tool set is what moves the cache prefix.

func TestService_Stream_CapturesAssembledMessagesAndToolNames(t *testing.T) {
	ts := sseServer(t, 200, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: [DONE]\n\n")
	client, _ := NewClientWithHTTP(&Provider{Name: "p1", URL: ts.URL, Format: FormatOpenAI}, ts.Client())
	svc, _ := NewService(ServiceConfig{Primary: "p1"}, nil)
	svc.providers["p1"] = client

	const memoryLine = "Operator prefers replies under 50 words."
	obs := newRecordingObserver()
	turnCtx := core.WithLLMCaller(WithInferenceObserver(context.Background(), obs), core.LLMCallerPipeline)
	chunks, errs := svc.Stream(turnCtx, &Request{
		Model: "p1/m1",
		Messages: []Message{
			{Role: "system", Content: "You are the EA.", ContextKind: ContextKindSystem},
			{Role: "system", Content: memoryLine, ContextKind: ContextKindMemory},
			{Role: "user", Content: "hi"},
		},
		Tools: []ToolDef{
			{Type: "function", Function: ToolFuncDef{Name: "recall_memory"}},
			{Type: "function", Function: ToolFuncDef{Name: "request_tools"}},
		},
	})
	if _, err := drain(t, chunks, errs); err != nil {
		t.Fatalf("stream: %v", err)
	}

	raw, _ := obs.summary["request_messages_json"].(string)
	if raw == "" {
		t.Fatal("a streamed turn must record request_messages_json; it recorded nothing")
	}
	var got capturedPrompt
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("request_messages_json is not a capture: %v", err)
	}
	if got.TotalMessages != 3 || len(got.Messages) != 3 {
		t.Fatalf("captured %d/%d messages, want the 3 assembled ones", len(got.Messages), got.TotalMessages)
	}
	if got.Messages[1].ContextKind != ContextKindMemory || got.Messages[1].Content != memoryLine {
		t.Errorf("the memory block the model saw is missing from the capture: %#v", got.Messages[1])
	}

	var started *observerEvent
	for i := range obs.events {
		if obs.events[i].eventType == "model_attempt_started" {
			started = &obs.events[i]
		}
	}
	if started == nil {
		t.Fatal("no model_attempt_started event")
	}
	if want := []string{"recall_memory", "request_tools"}; !reflect.DeepEqual(started.details["tool_names"], want) {
		t.Errorf("tool_names = %#v, want %v in wire order", started.details["tool_names"], want)
	}
}

// A judge runs inside the turn and shares its observer. Its call must not replace the turn's
// captured prompt, or a bleed RCA would read the judge's prompt as the one the EA answered from.
func TestService_JudgeCallDoesNotReplaceTheTurnCapture(t *testing.T) {
	ts := sseServer(t, 200, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: [DONE]\n\n")
	client, _ := NewClientWithHTTP(&Provider{Name: "p1", URL: ts.URL, Format: FormatOpenAI}, ts.Client())
	svc, _ := NewService(ServiceConfig{Primary: "p1"}, nil)
	svc.providers["p1"] = client

	obs := newRecordingObserver()
	base := WithInferenceObserver(context.Background(), obs)
	stream := func(ctx context.Context, content string) {
		chunks, errs := svc.Stream(ctx, &Request{Model: "p1/m1", Messages: []Message{{Role: "user", Content: content}}})
		if _, err := drain(t, chunks, errs); err != nil {
			t.Fatalf("stream: %v", err)
		}
	}
	stream(core.WithLLMCaller(base, core.LLMCallerPipeline), "the operator's question")
	stream(core.WithLLMCaller(base, "draft_answer_judge"), "judge this draft")

	raw, _ := obs.summary["request_messages_json"].(string)
	var got capturedPrompt
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("request_messages_json is not a capture: %v", err)
	}
	if len(got.Messages) != 1 || got.Messages[0].Content != "the operator's question" {
		t.Fatalf("capture holds %#v, want the turn's own prompt", got.Messages)
	}
}
