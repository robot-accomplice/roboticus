package daemon

import (
	"testing"

	"roboticus/internal/llm"
)

// The live-probe finding (F-PR-1): with the chat host DISABLED, the daemon registered its route
// anyway as a "last resort", on the reasoning that a down route costs nothing because the breaker
// skips it. A live instance falsified that. On a config with an empty fallback chain, an unpinned
// call (empty req.Model -- the grounding judge and other internal callers) reached the route, the
// breaker opened on connection-refused, and EVERY message request 500'd while the healthy
// configured primary was never tried for that call.
//
// This test covers the BENCHMARK RUNTIME's guard (pruneUnreachableBundledChat), which is a separate
// implementation of the same rule with its own callers. Its previous caption claimed to pin the boot
// seam, and it did not: the outage fix landed as inline logic in buildLLMService and had no coverage
// at all (KOP-99 (#333)). The boot path is now assembleChatProviders, tested in chat_route_assembly_test.go.
//
// Both are kept because both run. Two implementations of one rule is itself worth removing, and is
// tracked in KOP-101 (#335) as part of the wider single-source drift; until then, each is pinned where it lives
// rather than one standing in for the other.
func TestBundledChatRoute_BenchmarkRuntimePrunesUnreachableRoute(t *testing.T) {
	base := []llm.Provider{
		{Name: "deepseek"},
		{Name: llm.SidecarChatProviderName},
	}

	// Nothing serving the port: the bundled chat route must be dropped, so it can never be
	// selected for a completion the operator's config said not to run.
	got := pruneUnreachableBundledChat(base, func() bool { return false })
	for _, p := range got {
		if p.Name == llm.SidecarChatProviderName {
			t.Error("a bundled chat route was kept while nothing serves its port: it will fail on the request path, not skip for free")
		}
	}
	if len(got) != 1 || got[0].Name != "deepseek" {
		t.Errorf("other providers must be unaffected, got %+v", got)
	}

	// Something IS serving it: keep it. That is the case where the "activate at runtime without
	// rebuilding the router" benefit can actually pay off.
	kept := pruneUnreachableBundledChat(base, func() bool { return true })
	if len(kept) != 2 {
		t.Errorf("a reachable bundled chat route must be kept, got %+v", kept)
	}
}
