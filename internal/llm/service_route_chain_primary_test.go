package llm

import "testing"

// A bare model name must route to the PROVIDER half of the configured primary
// spec. The chain builder once used the whole "provider/model" spec as the
// provider name, so the single candidate matched no registered provider, the
// attempt loop skipped it without recording an error, and the turn failed with
// the generic "no providers available". On loyd (2026-11-21) that failed every
// benchmark row in 3 seconds and named neither the model nor the cause.
func TestBuildProviderChain_BareModelRoutesToPrimaryProviderNotTheWholeSpec(t *testing.T) {
	s := &Service{
		primary:   "local-chat/gemma-4-12b-it-q4",
		providers: map[string]*Client{"local-chat": {}},
	}

	chain, err := s.buildProviderChain(&Request{Model: "gemma-4-12b-it-q4"})
	if err != nil {
		t.Fatalf("buildProviderChain: %v", err)
	}
	if len(chain) != 1 {
		t.Fatalf("want 1 candidate, got %d: %+v", len(chain), chain)
	}
	if chain[0].provider != "local-chat" {
		t.Errorf("provider = %q, want %q", chain[0].provider, "local-chat")
	}
	if _, ok := s.providers[chain[0].provider]; !ok {
		t.Errorf("candidate provider %q is not registered, so the attempt loop will skip it", chain[0].provider)
	}
	if chain[0].model != "gemma-4-12b-it-q4" {
		t.Errorf("model = %q, want %q", chain[0].model, "gemma-4-12b-it-q4")
	}
}
