package llm

import (
	"context"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

// proseUnderRequired is the shape loyd returned in turns 554ea9c0 and 0d2e2cba
// (2026-11-18): tool_choice=required was set, the provider honors it, and the
// model answered in prose with no tool call.
func proseUnderRequired(finish string) *mockHTTP {
	return &mockHTTP{
		statusCode: 200,
		body: `{
			"id": "prose",
			"model": "gpt-4",
			"choices": [{"message": {"content": "Here is the answer from what I already know."}, "finish_reason": "` + finish + `"}],
			"usage": {"prompt_tokens": 4359, "completion_tokens": 18}
		}`,
	}
}

func requiredToolRequest() *Request {
	return &Request{
		Model:      "gpt-4",
		Messages:   []Message{{Role: "user", Content: "what changed in the repo today?"}},
		Tools:      []ToolDef{{Type: "function", Function: ToolFuncDef{Name: "read_file"}}},
		ToolChoice: ToolChoiceRequired,
	}
}

func singleRouteService(t *testing.T, mock *mockHTTP, store *db.Store) *Service {
	t.Helper()
	client, _ := NewClientWithHTTP(&Provider{Name: "only-p", URL: "http://mock", Format: FormatOpenAI, IsLocal: true}, mock)
	svc, _ := NewService(ServiceConfig{Primary: "only-p"}, store)
	svc.providers["only-p"] = client
	return svc
}

func eventsOfType(obs *recordingObserver, eventType string) []observerEvent {
	var out []observerEvent
	for _, e := range obs.events {
		if e.eventType == eventType {
			out = append(out, e)
		}
	}
	return out
}

// Fix 2. On loyd only one model is present. The harness rejected the model's
// reply because it had no tool call, had no other model to try, and failed the
// turn. With one route there is nothing to fall back to, so the harness must
// trust the model: deliver the reply and record that the required tool call did
// not happen. It must never record a fallback.
func TestRequiredToolChoice_SingleRoute_TrustsModelReply(t *testing.T) {
	obs := newRecordingObserver()
	ctx := WithInferenceObserver(context.Background(), obs)
	svc := singleRouteService(t, proseUnderRequired("stop"), nil)

	resp, err := svc.Complete(ctx, requiredToolRequest())
	if err != nil {
		t.Fatalf("one route and no tool call must deliver the reply, got error: %v", err)
	}
	if resp.Content == "" {
		t.Fatal("delivered reply lost its content")
	}
	if got := eventsOfType(obs, "fallback_triggered"); len(got) != 0 {
		t.Fatalf("one-route chain recorded a fallback: %+v", got)
	}
	accepted := eventsOfType(obs, "required_tool_choice_unmet_accepted")
	if len(accepted) != 1 {
		t.Fatalf("want one required_tool_choice_unmet_accepted event, got %d", len(accepted))
	}
	if accepted[0].details["reason_code"] != "model_ignored_required_tool_choice" {
		t.Fatalf("reason_code = %v", accepted[0].details["reason_code"])
	}
}

// Fix 2, multi-route. A later route may still answer with a tool call. When
// every later route fails, the harness must deliver the held reply, not a
// terminal "all providers failed".
func TestRequiredToolChoice_LaterRouteFails_DeliversHeldReply(t *testing.T) {
	first, _ := NewClientWithHTTP(&Provider{Name: "first-p", URL: "http://mock", Format: FormatOpenAI}, proseUnderRequired("stop"))
	second, _ := NewClientWithHTTP(&Provider{Name: "second-p", URL: "http://mock", Format: FormatOpenAI}, &mockHTTP{statusCode: 500, body: `{"error":"down"}`})
	svc, _ := NewService(ServiceConfig{Primary: "first-p", Fallbacks: []string{"second-p"}}, nil)
	svc.providers["first-p"] = first
	svc.providers["second-p"] = second

	resp, err := svc.Complete(context.Background(), requiredToolRequest())
	if err != nil {
		t.Fatalf("a held reply must be delivered when no later route succeeds: %v", err)
	}
	if resp.Provider != "first-p" {
		t.Fatalf("delivered provider = %q, want first-p", resp.Provider)
	}
}

// Fix 3. finish_reason=length means the model hit the output cap. It did not
// ignore the tool instruction, and the record must not say that it did.
func TestRequiredToolChoice_LengthFinish_RecordsTruncation(t *testing.T) {
	obs := newRecordingObserver()
	ctx := WithInferenceObserver(context.Background(), obs)
	svc := singleRouteService(t, proseUnderRequired("length"), nil)

	if _, err := svc.Complete(ctx, requiredToolRequest()); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	accepted := eventsOfType(obs, "required_tool_choice_unmet_accepted")
	if len(accepted) != 1 {
		t.Fatalf("want one accepted event, got %d", len(accepted))
	}
	if got := accepted[0].details["reason_code"]; got != "model_truncated_under_required_tool_choice" {
		t.Fatalf("reason_code = %v, want model_truncated_under_required_tool_choice", got)
	}
}

// Fix 5. A rejected attempt still spent tokens. Turn 0d2e2cba showed 0 tokens
// for its rejected attempts, which hid most of the prompt cost. Every attempt
// that got a response must record model_attempt_finished with its tokens.
func TestRequiredToolChoice_RejectedAttemptRecordsUsage(t *testing.T) {
	first, _ := NewClientWithHTTP(&Provider{Name: "first-p", URL: "http://mock", Format: FormatOpenAI}, proseUnderRequired("stop"))
	second, _ := NewClientWithHTTP(&Provider{Name: "second-p", URL: "http://mock", Format: FormatOpenAI}, &mockHTTP{
		statusCode: 200,
		body:       `{"id":"tc","model":"gpt-4","choices":[{"message":{"content":"","tool_calls":[{"id":"c1","type":"function","function":{"name":"read_file","arguments":"{}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":10,"completion_tokens":3}}`,
	})
	svc, _ := NewService(ServiceConfig{Primary: "first-p", Fallbacks: []string{"second-p"}}, nil)
	svc.providers["first-p"] = first
	svc.providers["second-p"] = second
	obs := newRecordingObserver()
	ctx := WithInferenceObserver(context.Background(), obs)

	resp, err := svc.Complete(ctx, requiredToolRequest())
	if err != nil || len(resp.ToolCalls) != 1 {
		t.Fatalf("second route must deliver its tool call: resp=%+v err=%v", resp, err)
	}
	finished := eventsOfType(obs, "model_attempt_finished")
	if len(finished) != 2 {
		t.Fatalf("want 2 model_attempt_finished events (rejected + delivered), got %d", len(finished))
	}
	if finished[0].status != "rejected" || finished[0].details["tokens_in"] != 4359 {
		t.Fatalf("rejected attempt event = status %q tokens_in %v", finished[0].status, finished[0].details["tokens_in"])
	}
	if finished[1].status != "ok" {
		t.Fatalf("delivered attempt status = %q, want ok", finished[1].status)
	}
}

// Fix 5. The cost row must carry the turn id from the context. In production
// every inference_costs row had an empty turn_id, so the 132 s concurrent call
// (4,359 in, 18 out) could not be tied to its turn.
func TestCostRow_CarriesTurnIDFromContext(t *testing.T) {
	store := tempStore(t)
	svc := singleRouteService(t, &mockHTTP{
		statusCode: 200,
		body:       `{"id":"ok","model":"gpt-4","choices":[{"message":{"content":"hi"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":2}}`,
	}, store)
	ctx := core.WithTurnID(context.Background(), "turn-554ea9c0")

	if _, err := svc.Complete(ctx, &Request{Model: "gpt-4", Messages: []Message{{Role: "user", Content: "hi"}}}); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	svc.Drain(5 * time.Second)

	var turnID string
	if err := store.QueryRowContext(context.Background(), `SELECT turn_id FROM inference_costs LIMIT 1`).Scan(&turnID); err != nil {
		t.Fatalf("query cost row: %v", err)
	}
	if turnID != "turn-554ea9c0" {
		t.Fatalf("cost row turn_id = %q, want turn-554ea9c0", turnID)
	}
}
