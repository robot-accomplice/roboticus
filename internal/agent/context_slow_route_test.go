package agent

import (
	"strings"
	"testing"

	"roboticus/internal/core"
)

// On a slow local route the context builder caps the total budget to a generous ceiling,
// trimming deep history (uncached prefill dominates local latency) — but ONLY when the
// resolved budget exceeds the ceiling, and the latest user message always survives (#29).
func TestBuildRequest_SlowLocalRouteTrimsHistory(t *testing.T) {
	makeBuilder := func() *ContextBuilder {
		cfg := DefaultContextConfig()
		cfg.CharsPerToken = 4
		// A large model window, so the resolved budget sits well above the slow-route ceiling
		// and the cap vs no-cap comparison is meaningful. Sized from the window rather than a
		// tier: ContextConfig no longer carries a caller-selectable one (fallbackContextBudgetTier).
		cfg.BudgetConfig = &core.ContextBudgetConfig{L0: 4096, L1: 8192, L2: 16384, L3: 32768}
		cfg.ModelContextWindow = 65536
		return NewContextBuilder(cfg)
	}
	// Build a long conversation that overflows even the L3 budget, so the cap vs no-cap
	// difference is a real change in how much history is admitted.
	seed := func(cb *ContextBuilder, slowLocal bool) int {
		sess := NewSession("s1", "agent-id", "Test")
		for i := 0; i < 120; i++ {
			sess.AddUserMessage("user turn " + strings.Repeat("x", 1200))
			sess.AddAssistantMessage("assistant turn "+strings.Repeat("y", 1200), nil)
		}
		const latest = "FINAL user question that must survive"
		sess.AddUserMessage(latest)
		sess.SetSlowLocalRoute(slowLocal)

		req := cb.BuildRequest(sess)
		historyBytes, latestPresent := 0, false
		for _, m := range req.Messages {
			// Non-system content is the history/continuity payload the budget governs;
			// tokens (not message count) are what drives prefill latency.
			if m.Role == "user" || m.Role == "assistant" {
				historyBytes += len(m.Content)
			}
			if m.Role == "user" && strings.Contains(m.Content, latest) {
				latestPresent = true
			}
		}
		if !latestPresent {
			t.Fatalf("latest user message must always be included (slowLocal=%v)", slowLocal)
		}
		return historyBytes
	}

	full := seed(makeBuilder(), false)
	trimmed := seed(makeBuilder(), true)
	if trimmed >= full {
		t.Fatalf("slow-local route must admit LESS history payload: full=%d trimmed=%d", full, trimmed)
	}
}

// EffectiveSlowRouteBudget resolves the operator override when set, else the default.
func TestEffectiveSlowRouteBudget(t *testing.T) {
	if got := (core.ContextBudgetConfig{}).EffectiveSlowRouteBudget(); got != core.DefaultSlowRouteContextBudget {
		t.Fatalf("unset must resolve to the default, got %d", got)
	}
	if got := (core.ContextBudgetConfig{SlowRouteBudget: 4096}).EffectiveSlowRouteBudget(); got != 4096 {
		t.Fatalf("operator override must win, got %d", got)
	}
}
