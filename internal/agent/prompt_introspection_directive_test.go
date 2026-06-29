package agent

import (
	"strings"
	"testing"
)

// The introspection-completeness directive must ride the CapabilitySummary gate
// (the runtime sets that only for self-assessment turns) AND live in the dynamic
// tail, so it shapes a "what can you do" turn for full coverage without becoming
// always-on prompt-budget bloat on the slow local model.
func TestIntrospectionSummaryDirective_GatedOnCapabilitySummary(t *testing.T) {
	const marker = "## Capability Coverage"

	withSummary := BuildSystemPrompt(PromptConfig{
		AgentName:         "Duncan",
		BudgetTier:        2,
		CapabilitySummary: "tools: 12; memory tiers populated; local model",
	})
	if !strings.Contains(withSummary, marker) {
		t.Fatalf("introspection-summary turn must carry the completeness directive %q", marker)
	}

	withoutSummary := BuildSystemPrompt(PromptConfig{
		AgentName:  "Duncan",
		BudgetTier: 2,
	})
	if strings.Contains(withoutSummary, marker) {
		t.Fatalf("non-introspection turn must NOT carry the directive (always-on bloat): %q present", marker)
	}
}
