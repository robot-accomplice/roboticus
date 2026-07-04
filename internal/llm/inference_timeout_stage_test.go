package llm

import "testing"

// inferenceTimeoutStage labels a deadline timeout so a "provider_timeout" event is
// self-diagnosable. WHY it matters: a TTFT stall (no bytes yet — the model is still
// loading/computing) and a mid-stream stall are different failures that demand
// different fixes; collapsing both to "provider_timeout" hid that distinction.
func TestInferenceTimeoutStage(t *testing.T) {
	if got := inferenceTimeoutStage(nil); got != "awaiting_response" {
		t.Fatalf("no response bytes -> awaiting_response, got %q", got)
	}
	if got := inferenceTimeoutStage([]byte{}); got != "awaiting_response" {
		t.Fatalf("empty response -> awaiting_response, got %q", got)
	}
	if got := inferenceTimeoutStage([]byte(`{"partial":`)); got != "mid_response" {
		t.Fatalf("partial response bytes -> mid_response, got %q", got)
	}
}
