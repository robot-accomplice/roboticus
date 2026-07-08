package llm

import "testing"

// F-A5: the router must drop routes the agent loop excluded after a no-progress churn,
// preserve order, and NEVER strand (avoiding all routes falls back to the full chain).
func TestFilterAvoidedRoutes(t *testing.T) {
	chain := []providerModel{{"moonshot", "kimi"}, {"deepseek", "chat"}, {"openrouter", "gpt"}}

	// Avoid one route -> it's dropped, remaining order preserved.
	got := filterAvoidedRoutes(&Request{AvoidRoutes: []string{"moonshot/kimi"}}, chain)
	if len(got) != 2 || got[0].provider != "deepseek" || got[1].provider != "openrouter" {
		t.Fatalf("avoid one: got %+v, want [deepseek/chat openrouter/gpt]", got)
	}

	// Avoid ALL routes -> never strand: the full chain is returned.
	all := filterAvoidedRoutes(&Request{AvoidRoutes: []string{"moonshot/kimi", "deepseek/chat", "openrouter/gpt"}}, chain)
	if len(all) != 3 {
		t.Fatalf("never-strand: want full 3-route chain when all avoided, got %d", len(all))
	}

	// No avoidance -> chain unchanged.
	if none := filterAvoidedRoutes(&Request{}, chain); len(none) != 3 {
		t.Fatalf("no avoid: want unchanged chain, got %d", len(none))
	}
}
