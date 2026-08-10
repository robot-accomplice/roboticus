package agent

import (
	"fmt"
	"testing"

	"roboticus/internal/llm"
)

// TestToolSchemaCost_IsChargedExactlyOnce pins the single-charge invariant.
//
// THE DEFECT: tool schemas were subtracted from the budget TWICE. injectPreamble seeded
// st.budget from budgetAfterToolSchemas(), which deducts the serialized schema cost, and then
// st.remaining deducted st.toolTokCount for the same schemas again.
//
// Each subtraction was defensible alone. The pre-reserve exists because schemas ride on the
// request's Tools field rather than in messages, so a message-token count is blind to them — an
// uncounted 16,700-token request was once rejected outright by the provider. The later deduction
// exists because remaining governs how much history fits.
//
// WHY IT SURVIVED: the two disagree about WHEN tools exist. Hydration happens between them. On the
// daemon path cb.toolDefs is still empty at the pre-reserve, so the reserve is 0 and the charge
// lands exactly once — correct by accident. When tools are set before the build (streaming,
// benchmarks, every test that calls SetTools), both fire: measured at budget 12288 -> 8062 with
// remaining going NEGATIVE at -1948, i.e. history selection running against a budget already
// overspent before one message was considered.
//
// The property is path-independence: the same tool set must cost the same, however it arrived.
func TestToolSchemaCost_IsChargedExactlyOnce(t *testing.T) {
	cfg := ContextConfig{ModelContextWindow: 16384, InputBudgetFraction: 0.75, CharsPerToken: 4}
	cb := NewContextBuilder(cfg)
	cb.SetSystemPrompt(tokensOfChars(500))
	cb.SetMemory(tokensOfChars(100))
	defs := make([]llm.ToolDef, 0, 6)
	for i := range 6 {
		defs = append(defs, fatToolDef(fmt.Sprintf("tool_%d", i), 120))
	}
	cb.SetTools(defs)

	session := NewSession("sess-charge-parity", "agent-1", "TestBot")
	session.AddUserMessage("do the thing")

	st := cb.injectPreamble(session, nil)

	// The budget the preamble works against must be the model's real input budget, not one with a
	// variable amount already removed: every share derived from it (conversationFloor, the soul
	// cap, the resident-memory cap, the tool allotment) is otherwise a share of a moving number.
	if want := cfg.effectiveBudget(); st.budget != want {
		t.Errorf("st.budget = %d, want %d (the input budget, with tool cost charged once via "+
			"toolTokCount rather than pre-deducted as well)", st.budget, want)
	}
	// And remaining must be exactly the budget minus each component, counted once each.
	want := st.budget - st.sysTokCount - st.memTokCount - st.toolTokCount - st.overlayTokCount
	if st.remaining != want {
		t.Errorf("st.remaining = %d, want %d: a component is charged more than once", st.remaining, want)
	}
	if st.remaining < 0 {
		t.Errorf("remaining went negative (%d): the budget was overspent before any history was "+
			"selected, which is the double-charge signature", st.remaining)
	}
}
