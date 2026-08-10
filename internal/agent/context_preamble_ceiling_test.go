package agent

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"roboticus/internal/llm"
)

// tokensOfChars builds a string that estimateTokens (CharsPerToken=4) values at ~tokens.
func tokensOfChars(tokens int) string { return strings.Repeat("x", tokens*4) }

// fatToolDef returns a tool definition whose rendered schema costs roughly tokens.
func fatToolDef(name string, tokens int) llm.ToolDef {
	params, _ := json.Marshal(map[string]any{
		"type":       "object",
		"properties": map[string]any{"q": map[string]any{"type": "string", "description": tokensOfChars(tokens)}},
	})
	return llm.ToolDef{Type: "function", Function: llm.ToolFuncDef{
		Name: name, Description: "d", Parameters: params,
	}}
}

// TestPreambleCeiling_ConversationFloorSurvivesGroundingAndOverlay is the occupancy invariant:
// after every non-history component has taken its share, a turn must still be left the reserved
// conversation floor for its own history and current-turn evidence. A turn assembled with less
// room than that cannot see the work it just did, which is the state a model starts confabulating
// from.
//
// RECORDED FAILURE this encodes (turn 3c28a7a0, 2026-08-10, prod state.db + daemon log):
//
//	budget=1584 system_prompt_tokens=3684 tool_def_tokens=3730 memory_tokens=246
//	current_turn_tokens=7990   → "context budget exhausted by system prompt + memory + tool defs"
//
// 10,704 tokens of fixed preamble against a 12,288 budget left 1,584 (13%) for a turn needing
// 7,990, and the model degraded into fabricating shell commands.
//
// WHY IT HAPPENS, and why one cap cannot be blamed: injectPreamble bounds the tool schemas at
// line 224 against sysTokCount + memTokCount, but the dynamic grounding tail is added to
// sysTokCount afterwards (line 251) and the trailing overlay is resolved after that (line 254).
// The tool budget therefore reserves budget/toolPreambleReserveDivisor for "the catalog PLUS a
// minimum conversation/overlay floor" while being blind to two components that then spend it —
// and the overlay's own cap is budget/2 PER NOTE, twice the entire reserve it is supposed to fit
// inside. Each cap is individually defensible; together they leave nothing.
func TestPreambleCeiling_ConversationFloorSurvivesGroundingAndOverlay(t *testing.T) {
	cb := NewContextBuilder(ContextConfig{
		ModelContextWindow:  16384, // the bundled 3B's ctx-size, as prod resolved it
		InputBudgetFraction: 0.75,  // → budget 12288
		CharsPerToken:       4,
		SoulMaxContextPct:   0.4,
	})
	cb.SetSystemPrompt(tokensOfChars(2100))
	cb.SetDynamicGroundingTail(tokensOfChars(1550)) // together ≈ the recorded 3684
	cb.SetMemory(tokensOfChars(246))
	defs := make([]llm.ToolDef, 0, 13)
	for i := range 13 {
		defs = append(defs, fatToolDef(fmt.Sprintf("tool_%d", i), 287)) // ≈ the recorded 3730
	}
	cb.SetTools(defs)

	session := NewSession("sess-preamble-ceiling", "agent-1", "TestBot")
	session.AddUserMessage("find CTO roles in Geneva and open the listing")

	// The continuation-artifact brief, at the size the recorded turn carried.
	st := cb.injectPreamble(session, []string{tokensOfChars(3044)})

	floor := st.budget / toolPreambleReserveDivisor
	if st.remaining < floor {
		t.Errorf("conversation floor breached: remaining=%d < floor=%d (budget=%d, sys=%d, mem=%d, tools=%d).\n"+
			"Every non-history component is capped against the same budget without seeing the others, so "+
			"together they leave the turn no room for its own evidence.",
			st.remaining, floor, st.budget, st.sysTokCount, st.memTokCount, st.toolTokCount)
	}
}
