package llm

import (
	"testing"

	"roboticus/internal/core"
)

// TestRoutingModePrimary_PinsAcrossSpecSpellings is the inert-pin regression.
//
// THE DEFECT: router_select.go compared `m.Model == r.primary` directly. RouteTarget.Model holds
// the BARE model name ("Qwen2.5-3B-Instruct-Q4_K_M.gguf", service.go:129) while r.primary holds
// whatever the operator wrote in models.primary, which in production is the FULL spec
// ("bundled-llama.cpp/Qwen2.5-3B-Instruct-Q4_K_M.gguf", daemon_phases.go:80). Two spellings of one
// model, compared with ==, so the pin could never match and models.routing.mode = 'primary' did
// nothing at all.
//
// Recorded proof it was inert (turn 3c28a7a0, prod state.db): routing_chain_built lists the 3B in
// request_eligible_candidates, so the pin's loop DID see it, and requested_model is still
// deepseek/deepseek-v4-flash on all 73 attempts.
//
// Both spellings must pin, because both are legal in models.primary and the operator's intent does
// not change with the spelling they chose.
func TestRoutingModePrimary_PinsAcrossSpecSpellings(t *testing.T) {
	targets := []RouteTarget{
		{Provider: "deepseek", Model: "deepseek-v4-flash"},
		{Provider: "bundled-llama.cpp", Model: "Qwen2.5-3B-Instruct-Q4_K_M.gguf"},
	}
	for _, spelling := range []string{
		"bundled-llama.cpp/Qwen2.5-3B-Instruct-Q4_K_M.gguf", // the production spelling
		"Qwen2.5-3B-Instruct-Q4_K_M.gguf",                   // bare name
	} {
		r := NewRouter(targets, RouterConfig{Mode: core.RoutingModePrimary, Primary: spelling})
		got := r.Select(&Request{})
		if got.Model != "Qwen2.5-3B-Instruct-Q4_K_M.gguf" {
			t.Errorf("primary=%q: Select routed to %q/%q; the configured pin must win",
				spelling, got.Provider, got.Model)
		}
	}
}

// The pin must not match a DIFFERENT model that merely shares a suffix or provider. A matcher loose
// enough to fix the spelling bug and loose enough to pin the wrong model has traded one defect for
// a worse one.
func TestRoutingModePrimary_DoesNotPinANearMiss(t *testing.T) {
	targets := []RouteTarget{
		{Provider: "deepseek", Model: "deepseek-v4-flash"},
		{Provider: "bundled-llama.cpp", Model: "Qwen2.5-7B-Instruct-Q4_K_M.gguf"},
	}
	r := NewRouter(targets, RouterConfig{
		Mode:    core.RoutingModePrimary,
		Primary: "bundled-llama.cpp/Qwen2.5-3B-Instruct-Q4_K_M.gguf", // 3B is NOT configured
	})
	got := r.Select(&Request{})
	if got.Model == "Qwen2.5-7B-Instruct-Q4_K_M.gguf" {
		t.Error("the pin matched a different model (7B) than the one configured (3B); " +
			"a spelling-tolerant match must still be an identity match")
	}
}

// A pin naming a model that is not eligible must fall through rather than strand the turn: the pin
// states a preference, it cannot lift a ban or conjure a route.
func TestRoutingModePrimary_UnusablePinFallsThrough(t *testing.T) {
	targets := []RouteTarget{{Provider: "deepseek", Model: "deepseek-v4-flash"}}
	r := NewRouter(targets, RouterConfig{
		Mode:    core.RoutingModePrimary,
		Primary: "bundled-llama.cpp/Qwen2.5-3B-Instruct-Q4_K_M.gguf",
	})
	if got := r.Select(&Request{}); got.Model != "deepseek-v4-flash" {
		t.Errorf("an unusable pin must fall through to an eligible route; got %q", got.Model)
	}
}
