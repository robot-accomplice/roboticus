package llm

import (
	"encoding/json"
	"strings"
	"testing"
)

// The request envelope is the exact wire body an RCA replays. At 32 KB it was cut on 73 of 480
// model calls in the 2026-10-01 baseline soak (every long-history turn), so the turn that most needed
// a replay (long_mixed_topic_continuity, 24 turns of history) kept only its first 32,758 characters:
// the trailing system block and the final question were gone, and the RCA could not be done.

func bodyOfSize(n int) []byte {
	pad := strings.Repeat("x", n-len(`{"messages":[{"role":"user","content":""}]}`))
	return []byte(`{"messages":[{"role":"user","content":"` + pad + `"}]}`)
}

func TestAddTraceEnvelope_KeepsALongHistoryRequestWhole(t *testing.T) {
	d := map[string]any{}
	body := bodyOfSize(100 * 1024) // a 24-turn history on the 3B is in this range
	addTraceEnvelope(d, "provider_request", body)
	if d["provider_request_truncated"] != false {
		t.Fatalf("a 100 KB request must not be truncated; details = %v", d["provider_request_truncated"])
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(d["provider_request_json"].(string)), &parsed); err != nil {
		t.Fatalf("the stored request must parse, or it cannot be replayed: %v", err)
	}
	if d["provider_request_bytes"] != len(body) {
		t.Fatalf("provider_request_bytes = %v, want %d", d["provider_request_bytes"], len(body))
	}
}

func TestAddTraceEnvelope_RecordsTheRealSizeWhenItMustTruncate(t *testing.T) {
	d := map[string]any{}
	body := bodyOfSize(traceEnvelopeMaxBytes + 1)
	addTraceEnvelope(d, "provider_response", body)
	if d["provider_response_truncated"] != true || len(d["provider_response_json"].(string)) != traceEnvelopeMaxBytes {
		t.Fatalf("an oversized body must be truncated to the cap and flagged")
	}
	if d["provider_response_bytes"] != len(body) {
		t.Fatalf("the full size must survive truncation; got %v, want %d", d["provider_response_bytes"], len(body))
	}
}

func TestAddTraceEnvelope_EmptyBodyAddsNothing(t *testing.T) {
	d := map[string]any{}
	addTraceEnvelope(d, "provider_request", nil)
	if len(d) != 0 {
		t.Fatalf("an empty body must add no fields, as before; got %v", d)
	}
}
