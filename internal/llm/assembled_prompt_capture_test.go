// Bounds and shape of the assembled-prompt capture. The capture moved here from the pipeline
// (KOP-380) so it records the request actually sent, on the complete and stream paths alike.
package llm

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestCaptureAssembledPrompt_PreservesContextKindForBleedRCA locks the Rule-14
// instrumentation that makes a history-bleed RCA possible: each captured message
// carries its ContextKind, so a reader can tell whether a stale line entered via
// raw history (history) vs an off-topic summary (topic_summary) vs recall
// (memory) — role alone is ambiguous. A refactor that drops the field would
// re-blind this RCA, exactly the gap that kept the monolith bleed undiagnosable.
func TestCaptureAssembledPrompt_PreservesContextKindForBleedRCA(t *testing.T) {
	msgs := []Message{
		{Role: "system", Content: "preamble", ContextKind: ContextKindSystem},
		{Role: "system", Content: "[earlier topic summary]", ContextKind: ContextKindTopicSummary},
		{Role: "user", Content: "stale leaseback line", ContextKind: ContextKindHistory},
		{Role: "user", Content: "current request", ContextKind: ContextKindCurrentUser},
	}

	var capVal capturedPrompt
	if err := json.Unmarshal([]byte(captureAssembledPrompt(msgs)), &capVal); err != nil {
		t.Fatalf("decode captured prompt: %v", err)
	}
	if len(capVal.Messages) != len(msgs) {
		t.Fatalf("captured %d messages, want %d", len(capVal.Messages), len(msgs))
	}
	wantKinds := []string{
		ContextKindSystem, ContextKindTopicSummary,
		ContextKindHistory, ContextKindCurrentUser,
	}
	for i, want := range wantKinds {
		if capVal.Messages[i].ContextKind != want {
			t.Fatalf("message[%d] context_kind = %q, want %q (bleed RCA re-blinded)", i, capVal.Messages[i].ContextKind, want)
		}
	}
}

// TestCaptureAssembledPrompt_BoundsOversizedContentAndMarksTruncated asserts that
// an oversized message is clipped to the per-message cap, marked truncated with a
// total-bytes marker, and that the whole capture is bounded by the per-turn cap
// (never stored unbounded).
func TestCaptureAssembledPrompt_BoundsOversizedContentAndMarksTruncated(t *testing.T) {
	huge := strings.Repeat("x", maxCapturedMessageBytes*4)
	msgs := []Message{
		{Role: "user", Content: huge},
	}

	raw := captureAssembledPrompt(msgs)
	if len(raw) > maxCapturedPromptBytes*2 {
		// The serialized JSON has per-message/structural overhead, but it must be
		// bounded near the cap, not proportional to the 4x-oversized input.
		t.Fatalf("captured prompt JSON is not bounded: len=%d (per-turn cap=%d)", len(raw), maxCapturedPromptBytes)
	}

	var capVal capturedPrompt
	if err := json.Unmarshal([]byte(raw), &capVal); err != nil {
		t.Fatalf("decode captured prompt: %v", err)
	}
	if len(capVal.Messages) != 1 {
		t.Fatalf("captured %d messages, want 1", len(capVal.Messages))
	}
	m := capVal.Messages[0]
	if !m.Truncated {
		t.Fatalf("oversized message was not marked truncated")
	}
	if len(m.Content) > maxCapturedMessageBytes {
		t.Fatalf("message content not clipped to cap: len=%d, cap=%d", len(m.Content), maxCapturedMessageBytes)
	}
	if m.TotalBytes < len(huge) {
		t.Fatalf("total-bytes marker = %d, want >= original %d (self-describing capture lost)", m.TotalBytes, len(huge))
	}
}

// TestCaptureAssembledPrompt_BoundsTotalCapturedBytesAcrossManyMessages asserts the
// whole-turn cap holds even when each message is individually small but there are
// many of them (so the capture is marked clipped and stops, not unbounded).
func TestCaptureAssembledPrompt_BoundsTotalCapturedBytesAcrossManyMessages(t *testing.T) {
	var msgs []Message
	body := strings.Repeat("y", 1024)
	for i := 0; i < 200; i++ { // ~200KB raw, far over the per-turn cap
		msgs = append(msgs, Message{Role: "user", Content: body})
	}

	raw := captureAssembledPrompt(msgs)
	var capVal capturedPrompt
	if err := json.Unmarshal([]byte(raw), &capVal); err != nil {
		t.Fatalf("decode captured prompt: %v", err)
	}
	if !capVal.Clipped {
		t.Fatalf("expected the capture to be marked clipped when total exceeds the per-turn cap")
	}
	if len(capVal.Messages) >= len(msgs) {
		t.Fatalf("expected fewer captured messages than the %d supplied (per-turn cap not enforced); got %d", len(msgs), len(capVal.Messages))
	}
	if capVal.TotalMessages != len(msgs) {
		t.Fatalf("total-messages marker = %d, want %d (reader cannot tell how many were dropped)", capVal.TotalMessages, len(msgs))
	}
}

// The capture must record the tool-call PAIRING, because that is what a malformed request is made
// of and this capture is the only record of what was assembled.
//
// RECORDED (release soak 2026-08-15). A provider rejected an assembled request outright:
// "an assistant message with 'tool_calls' must be followed by tool messages responding to each
// 'tool_call_id'. The following tool_call_ids did not have response messages: request_tools:5".
// The capture stored role and content only, so the malformed pairing -- the entire substance of the
// failure -- was absent from recorded state. The RCA could establish THAT the request was malformed
// only because the provider happened to name the id in its error, and could not establish WHICH
// assembly step broke it. The next occurrence must be diagnosable from the trail alone.
func TestCaptureAssembledPrompt_RecordsToolCallPairing(t *testing.T) {
	msgs := []Message{
		{Role: "assistant", Content: "working", ToolCalls: []ToolCall{{ID: "request_tools:5"}}},
		{Role: "tool", ToolCallID: "request_tools:5", Content: "loaded"},
	}

	got := captureAssembledPrompt(msgs)

	for _, want := range []string{`"tool_call_ids":["request_tools:5"]`, `"tool_call_id":"request_tools:5"`} {
		if !strings.Contains(got, want) {
			t.Fatalf("capture cannot show the pairing (missing %s): %s", want, got)
		}
	}
}

// An ORPHANED call is exactly the shape the provider rejects, and it must be visible as such in the
// trail: the call id present with no answering message carrying it.
func TestCaptureAssembledPrompt_ShowsAnOrphanedToolCall(t *testing.T) {
	msgs := []Message{
		{Role: "assistant", Content: "working", ToolCalls: []ToolCall{{ID: "write_file:20"}}},
		{Role: "user", Content: "next question"},
	}

	got := captureAssembledPrompt(msgs)

	if !strings.Contains(got, `"tool_call_ids":["write_file:20"]`) {
		t.Fatalf("the requesting call is not recorded: %s", got)
	}
	if strings.Contains(got, `"tool_call_id":"write_file:20"`) {
		t.Fatalf("no message answered this call, so no tool_call_id should appear: %s", got)
	}
}
