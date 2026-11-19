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

// CC-1: failover on a sole provider does harm. The agent loop asks HasAlternateRoute
// before it avoids a churning route. When the chain holds only that route, the
// avoidance cannot move the next request anywhere (filterAvoidedRoutes never
// strands), so the loop must not claim an advance and must not re-run the same model.
func TestServiceHasAlternateRoute(t *testing.T) {
	req := &Request{Messages: []Message{{Role: "user", Content: "hi"}}}

	solo, _ := NewService(ServiceConfig{Primary: "local"}, nil)
	solo.providers["local"] = &Client{provider: &Provider{Name: "local"}}
	if solo.HasAlternateRoute(req, "local/qwen") {
		t.Fatal("one-route chain: want no alternate, so the loop does not advance onto the same model")
	}

	pair, _ := NewService(ServiceConfig{Primary: "local", Fallbacks: []string{"cloud/big"}}, nil)
	pair.providers["local"] = &Client{provider: &Provider{Name: "local"}}
	pair.providers["cloud"] = &Client{provider: &Provider{Name: "cloud"}}
	if !pair.HasAlternateRoute(req, "local/qwen") {
		t.Fatal("primary plus fallback: want an alternate route")
	}
	if pair.HasAlternateRoute(&Request{AvoidRoutes: []string{"cloud/big"}}, "local/qwen") {
		t.Fatal("fallback already avoided: want no alternate")
	}

	// A configured fallback whose provider is not registered is not a route the
	// service can try (completeWithFallback skips it), so it is not an alternate.
	unreg, _ := NewService(ServiceConfig{Primary: "local", Fallbacks: []string{"cloud/big"}}, nil)
	unreg.providers["local"] = &Client{provider: &Provider{Name: "local"}}
	if unreg.HasAlternateRoute(req, "local/qwen") {
		t.Fatal("unregistered fallback provider: want no alternate")
	}

	// The caller's request must not change.
	if req.Model != "" || len(req.AvoidRoutes) != 0 {
		t.Fatalf("HasAlternateRoute mutated the request: %+v", req)
	}
}
