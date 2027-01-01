package llm

import (
	"testing"

	"roboticus/internal/core"
)

// The config-repair migration in internal/core heals a stale "bundled-chat/bundled-local" routing
// pin to the canonical bundled chat route, which names the REAL packaged-floor GGUF (the
// bundled-local placeholder is retired). core cannot import llm, so the canonical route is declared
// there (core.BundledChatCanonicalPrimary, built from core.BundledChatFloorGGUFFile) and the llm
// catalog's floor entry derives its File from that same declaration.
//
// This test keeps the derivation honest from the llm side: it walks the OTHER route to the floor
// filename - through the catalog entry, GGUFSpec and SidecarChatRoutingSpec - and requires the
// result to equal what config repair will actually write. Re-literalising the catalog's File, or
// pointing the floor at a different catalog entry, makes the two disagree and fails here. That is
// the failure that matters: config repair healing live installs onto a route naming a GGUF that no
// longer ships.
func TestBundledChatCanonicalRouteID(t *testing.T) {
	if got := SidecarChatRoutingSpec(); got != core.BundledChatCanonicalPrimary {
		t.Fatalf("bundled chat routing spec is %q, but config repair heals models.primary to %q; "+
			"the catalog floor's File must derive from core.BundledChatFloorGGUFFile",
			got, core.BundledChatCanonicalPrimary)
	}
}
