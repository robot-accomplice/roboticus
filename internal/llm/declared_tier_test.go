package llm

import (
	"testing"

	"roboticus/internal/core"
)

// A DECLARED tier beats the name guess.
//
// THE DEFECT THIS CLOSES (KOP-17 (#248)): tier came from name substrings alone, and a substring table cannot
// know a model it has never seen. Measured on the models actually installed on this box:
// Qwen2.5-7B-Instruct reads as Small, and Qwen3-30B-A3B (the MoE in the hardware catalog) reads as
// Large on its 30B TOTAL parameters, even though only ~3B are active and it measurably outruns the 7B.
func TestResolveRouteTargetTier_DeclaredBeatsTheNameGuess(t *testing.T) {
	const moe = "bundled-llama.cpp/Qwen3-30B-A3B-Instruct-2507-Q4_K_M.gguf"
	if got := inferRouteTargetTier(moe); got != TierLarge {
		t.Fatalf("precondition: the name guess for the MoE is %v, expected TierLarge", got)
	}
	if got := resolveRouteTargetTier(moe, ModelPolicy{Tier: "medium"}); got != TierMedium {
		t.Errorf("declared tier ignored: got %v, want TierMedium", got)
	}
}

// An UNDECLARED tier changes nothing, so the change is additive and a config that declares no tier
// keeps exactly the behaviour it had.
func TestResolveRouteTargetTier_UndeclaredFallsBackToTheGuess(t *testing.T) {
	for _, model := range []string{
		"Qwen2.5-7B-Instruct-Q4_K_M.gguf",
		"moonshot/kimi-k2-turbo-preview",
		"some-model-nobody-has-seen",
	} {
		want := inferRouteTargetTier(model)
		for _, policy := range []ModelPolicy{{}, {Tier: ""}, {Tier: "   "}} {
			if got := resolveRouteTargetTier(model, policy); got != want {
				t.Errorf("%s with policy %+v: got %v, want the inferred %v", model, policy, got, want)
			}
		}
	}
}

// An UNPARSEABLE declaration falls back to the guess rather than failing the route. Validation rejects
// a bad value at config load, so reaching here with one means it arrived from somewhere validation does
// not cover -- and refusing to route a model over a malformed label would turn a cosmetic mistake into
// an outage.
func TestResolveRouteTargetTier_UnparseableDeclarationDoesNotBreakRouting(t *testing.T) {
	const model = "Qwen2.5-7B-Instruct-Q4_K_M.gguf"
	want := inferRouteTargetTier(model)
	for _, bad := range []string{"huge", "tier-3", "0", "LARGEST"} {
		if got := resolveRouteTargetTier(model, ModelPolicy{Tier: bad}); got != want {
			t.Errorf("tier %q: got %v, want the inferred %v (routing must not break on a bad label)", bad, got, want)
		}
	}
}

// Every accepted name parses, in any case. If this drifts from what core validation accepts, an
// operator can write a value that validates and is then silently ignored by the router.
func TestParseModelTier_AcceptsEveryValidName(t *testing.T) {
	want := map[string]ModelTier{
		"small": TierSmall, "medium": TierMedium, "large": TierLarge, "frontier": TierFrontier,
	}
	for name, tier := range want {
		for _, spelling := range []string{name, " " + name + " "} {
			got, ok := ParseModelTier(spelling)
			if !ok || got != tier {
				t.Errorf("ParseModelTier(%q) = %v, %v; want %v, true", spelling, got, ok, tier)
			}
		}
	}
	if _, ok := ParseModelTier(""); ok {
		t.Error("the empty string parsed as a tier; it must mean UNDECLARED")
	}
}

// The two definitions of the valid tier set MUST agree.
//
// core validates the declared value at config load; llm parses it at route construction. They are
// separate because core must not depend on llm. That makes them a DRIFT PAIR: if core accepted a name
// llm cannot parse, an operator would write a value that validates cleanly and is then silently
// ignored by the router -- a knob that reads as configured and does nothing, which is the exact class
// this release keeps finding. If llm parsed one core rejects, the value could never be set.
func TestDeclaredTierNames_CoreAndRouterAgree(t *testing.T) {
	for _, name := range core.ValidModelTierNames() {
		if _, ok := ParseModelTier(name); !ok {
			t.Errorf("core validation accepts %q but the router cannot parse it: an operator could set a "+
				"tier that passes validation and is silently ignored", name)
		}
	}
	// And the other direction: nothing the router accepts may be rejected by validation.
	for _, name := range []string{"small", "medium", "large", "frontier"} {
		if _, ok := ParseModelTier(name); !ok {
			continue
		}
		if !core.ValidModelTier(name) {
			t.Errorf("the router parses %q but core validation rejects it: the value could never be set", name)
		}
	}
}
