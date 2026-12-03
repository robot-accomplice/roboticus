package pipeline

import "testing"

func TestSynthesizePipelineResultFromToolObservations_SkipsStatusOnlyWebEvidence(t *testing.T) {
	session := NewSession("s", "a", "n")
	session.AddToolResult("call-1", "http_fetch", "Observed web evidence from https://apis.google.com: HTTP/1.1 200 OK.", false)

	if got := synthesizePipelineResultFromToolObservations(session); got != "" {
		t.Fatalf("status-only web observation must not become fallback user content: %q", got)
	}
}
