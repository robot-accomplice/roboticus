package llm

import "testing"

// TestAssessTargets_ExcludesNonToolModelForToolTurnWhenNoneCapable pins Defect B
// (routing capability gate): a tool-use turn whose only role-eligible target is a
// non-tool model must NOT leave that model request-eligible. Routing it sends tools
// to a model that returns "does not support tools" (400) — a framework-built
// invalid request that then cascades. Failing honestly (zero eligible -> "no
// tool-capable model available") is correct; a guaranteed-400 attempt is not. The
// prior code only applied the capability filter when a tool-capable model already
// existed, so when none did it routed to a non-tool model anyway.
func TestAssessTargets_ExcludesNonToolModelForToolTurnWhenNoneCapable(t *testing.T) {
	targets := []RouteTarget{{Model: "ollama/phi4-reasoning:14b", Provider: "ollama"}}
	req := &Request{AgentRole: "orchestrator", Tools: []ToolDef{{}}}
	out := assessTargetsForRequest(targets, req, nil, []string{"phi4-reasoning"})
	if len(out) != 1 {
		t.Fatalf("want 1 assessment, got %d", len(out))
	}
	if out[0].RequestEligible {
		t.Fatal("a non-tool model must not be request-eligible for a tool turn even when no tool-capable model exists; routing it guarantees a 'does not support tools' 400")
	}
	found := false
	for _, r := range out[0].ExclusionReasons {
		if r == "missing_tool_capability" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected missing_tool_capability exclusion, got %v", out[0].ExclusionReasons)
	}
}
