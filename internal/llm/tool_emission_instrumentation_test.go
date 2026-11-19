package llm

import "testing"

// TestRecordMalformedToolEmission_FiresOnUnrecoveredMarkers proves the raw
// parser-rejection signal is recorded to the turn diagnostic trail (not just a log
// line): a response carrying tool-call markers but zero parsed calls means the model
// tried to call a tool and we could not turn it into one. This is the malformed-
// emission rate — the number Arc B must be able to measure before/after any tool-
// calling reliability change (Rule 14/17). The offending bytes must be captured for RCA.
func TestRecordMalformedToolEmission_FiresOnUnrecoveredMarkers(t *testing.T) {
	obs := newRecordingObserver()
	resp := &Response{Content: `I'll run it: <tool_call name="bash">{"command":`} // markers present, truncated/unparseable, no ToolCalls
	recordMalformedToolEmission(obs, resp, providerModel{provider: "bundled", model: "qwen2.5-7b"})

	if len(obs.events) != 1 {
		t.Fatalf("want exactly 1 malformed-emission event, got %d", len(obs.events))
	}
	e := obs.events[0]
	if e.eventType != "tool_call_recovery_blocked" {
		t.Fatalf("event type = %q, want tool_call_recovery_blocked", e.eventType)
	}
	if e.details["provider"] != "bundled" || e.details["model"] != "qwen2.5-7b" {
		t.Fatalf("provider/model not recorded for RCA: %+v", e.details)
	}
	if s, _ := e.details["content_snippet"].(string); s == "" {
		t.Fatalf("content_snippet missing — RCA needs the offending bytes: %+v", e.details)
	}
}

// TestRecordMalformedToolEmission_SilentWhenCallParsed proves a turn whose tool call
// WAS parsed is not miscounted as a malformed emission, even if the raw content still
// contains marker-like text.
func TestRecordMalformedToolEmission_SilentWhenCallParsed(t *testing.T) {
	obs := newRecordingObserver()
	resp := &Response{
		Content:   `<tool_call name="bash">...`,
		ToolCalls: make([]ToolCall, 1),
	}
	recordMalformedToolEmission(obs, resp, providerModel{provider: "p", model: "m"})
	if len(obs.events) != 0 {
		t.Fatalf("want 0 events when a call was parsed, got %d", len(obs.events))
	}
}

// TestRecordMalformedToolEmission_SilentOnPlainAnswer proves an ordinary conversational
// answer with no tool syntax records nothing — the signal must not fire on every
// tool-less turn (that would swamp the real malformed rate).
func TestRecordMalformedToolEmission_SilentOnPlainAnswer(t *testing.T) {
	obs := newRecordingObserver()
	resp := &Response{Content: "Sure — the capital of France is Paris."}
	recordMalformedToolEmission(obs, resp, providerModel{provider: "p", model: "m"})
	if len(obs.events) != 0 {
		t.Fatalf("want 0 events for a plain answer, got %d", len(obs.events))
	}
}

// When a provider honours tool_choice=required but returns no tool call, the turn fails with
// "ignored tool_choice=required". The only record was a fallback event that carries no response
// bytes and is skipped for NoEscalate (measured) calls, so on the bench the trail could not say
// whether the model answered, narrated, or returned nothing. That blind spot hid a harness defect
// (required forced after the obligation was met). The response bytes must be recorded every time.
func TestRecordIgnoredRequiredToolChoice_CapturesResponseBytes(t *testing.T) {
	obs := newRecordingObserver()
	resp := &Response{Content: "I found 4 stored values about the deployment project.", FinishReason: "stop"}
	recordIgnoredRequiredToolChoice(obs, resp, providerModel{provider: "local-qwen", model: "qwen2.5-7b-instruct"})

	if len(obs.events) != 1 {
		t.Fatalf("want exactly 1 event, got %d", len(obs.events))
	}
	e := obs.events[0]
	if e.eventType != "required_tool_choice_ignored" {
		t.Fatalf("event type = %q, want required_tool_choice_ignored", e.eventType)
	}
	if e.details["provider"] != "local-qwen" || e.details["model"] != "qwen2.5-7b-instruct" {
		t.Fatalf("provider/model not recorded: %+v", e.details)
	}
	if e.details["content_snippet"] != resp.Content || e.details["finish_reason"] != "stop" {
		t.Fatalf("response bytes not recorded for RCA: %+v", e.details)
	}
}
