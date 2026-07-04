package llm

import "testing"

// The config-repair migration in internal/core rewrites a stale "bundled-chat/…"
// routing pin to the current canonical bundled chat id. core cannot import llm (import
// cycle), so it hardcodes that target ("bundled-llama.cpp/bundled-local"). This test
// pins the canonical id from the llm side: if the provider or model name changes, this
// fails and the core migration target (currentBundledChatProvider + the model in
// config_repair.go) must be updated in lockstep.
func TestBundledChatCanonicalRouteID(t *testing.T) {
	const want = "bundled-llama.cpp/bundled-local"
	if got := SidecarChatProviderName + "/" + SidecarChatModelName; got != want {
		t.Fatalf("canonical bundled chat route id is now %q, was %q — update the internal/core config-repair migration target to match", got, want)
	}
}
