package llm

import "testing"

// The config-repair migration in internal/core heals a stale "bundled-chat/bundled-local"
// routing pin to the current canonical bundled chat route, which names the REAL packaged-floor
// GGUF (the bundled-local placeholder is retired). core cannot import llm (import cycle), so it
// hardcodes that target. This test pins the canonical id from the llm side: if the provider or
// the packaged-floor GGUF filename changes, this fails and the core migration target
// (bundledChatCanonicalPrimary in config_repair.go) must be updated in lockstep.
func TestBundledChatCanonicalRouteID(t *testing.T) {
	want := SidecarChatProviderName + "/" + BundledChatGGUF.File
	if got := SidecarChatRoutingSpec(); got != want {
		t.Fatalf("canonical bundled chat route id is %q, want %q — update bundledChatCanonicalPrimary in internal/core/config_repair.go to match", got, want)
	}
}
