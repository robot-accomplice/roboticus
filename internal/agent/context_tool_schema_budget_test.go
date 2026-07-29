package agent

// Code organization: test file split by responsibility (~500-line cap).

import (
	"encoding/json"
	"strings"
	"testing"

	"roboticus/internal/llm"
)

// fatToolParameters is a realistic parameter schema: the PARAMETERS dominate a tool definition's
// size, so a name-and-description-only fixture would under-state the cost and let a name-only
// estimate pass a test the real request would fail.
const fatToolParameters = `{"type":"object","properties":{` +
	`"path":{"type":"string","description":"the absolute path to operate on, resolved against the workspace root"},` +
	`"query":{"type":"string","description":"the search expression, matched case-insensitively against content"},` +
	`"limit":{"type":"integer","description":"the maximum number of results to return, defaulting to twenty"}},` +
	`"required":["path"]}`

// The budget must account for the tool schemas that are actually sent.
//
// THE DEFECT THIS PINS, measured on a real run. The budget counted MESSAGES only, while tool
// schemas ride on the request's separate Tools field and are serialized into the prompt by the
// provider. They were invisible to the budgeter by construction. A MEMORY_RECALL:C4 turn against a
// 16384-token local sidecar budgeted 0.75 * 16384 = 12288 for messages, the schemas went on top,
// and the provider rejected the assembled request outright:
//
//	provider bundled-llama.cpp: request (16700 tokens) exceeds the available
//	context size (16384 tokens), try increasing it
//
// The turn produced nothing, and no amount of trimming HISTORY could have prevented it, because
// history was never the part that overflowed. Everything that reaches the model has to be counted
// by whatever decides how much fits, or that decision is about a different request than the one
// that gets sent.
func TestContextBuilder_BudgetReservesForToolSchemas(t *testing.T) {
	cfg := DefaultContextConfig()
	cfg.ModelContextWindow = 16384
	cfg.MaxTokens = 0

	bare := NewContextBuilder(cfg)
	withTools := NewContextBuilder(cfg)
	withTools.SetTools(fatToolDefs(24))

	bareBudget := bare.budgetAfterToolSchemas()
	toolBudget := withTools.budgetAfterToolSchemas()

	if toolBudget >= bareBudget {
		t.Fatalf("budget with %d tool schemas (%d) is not smaller than without them (%d); the "+
			"schemas are sent to the model and cost context, so a budget that ignores them "+
			"authorises a request larger than the window", 24, toolBudget, bareBudget)
	}
	reserve := withTools.toolSchemaTokens()
	if reserve <= 0 {
		t.Fatal("tool schemas estimated at zero tokens; the reserve cannot work")
	}
	if bareBudget-toolBudget != reserve {
		t.Fatalf("budget fell by %d but the schemas cost %d; the reserve must match what is sent",
			bareBudget-toolBudget, reserve)
	}
}

// A pathological tool set must not strip the budget to nothing. Sending a request made entirely of
// tool definitions, with no system prompt or memory, is a worse failure than the overflow the
// reserve exists to prevent.
func TestContextBuilder_ToolSchemaReserveKeepsAFloor(t *testing.T) {
	cfg := DefaultContextConfig()
	cfg.ModelContextWindow = 4096
	cfg.MaxTokens = 0

	cb := NewContextBuilder(cfg)
	cb.SetTools(fatToolDefs(400))

	if got := cb.budgetAfterToolSchemas(); got < toolSchemaFloorTokens {
		t.Fatalf("budget collapsed to %d under a huge tool set; the floor is %d", got, toolSchemaFloorTokens)
	}
}

// The floor is a floor, not a raise. A caller that deliberately budgeted less than the floor must
// not have its budget INCREASED by a reserve whose whole purpose is to take space away.
func TestContextBuilder_ToolSchemaReserveNeverRaisesASmallBudget(t *testing.T) {
	cfg := DefaultContextConfig()
	cfg.ModelContextWindow = 0
	cfg.BudgetConfig = nil
	cfg.MaxTokens = 256

	cb := NewContextBuilder(cfg)
	cb.SetTools(fatToolDefs(50))

	if got := cb.budgetAfterToolSchemas(); got > 256 {
		t.Fatalf("budget rose from 256 to %d; a reserve must never hand back more than it was given", got)
	}
}

// fatToolDefs builds tool definitions whose PARAMETER SCHEMA dominates, which is the realistic
// shape: a name-and-description-only fixture would under-state the cost and let a name-only
// estimate pass a test the real request would fail.
func fatToolDefs(n int) []llm.ToolDef {
	defs := make([]llm.ToolDef, 0, n)
	for i := 0; i < n; i++ {
		defs = append(defs, llm.ToolDef{
			Type: "function",
			Function: llm.ToolFuncDef{
				Name:        "tool_" + strings.Repeat("x", 8),
				Description: strings.Repeat("what this tool does, in detail. ", 6),
				Parameters:  json.RawMessage(fatToolParameters),
			},
		})
	}
	return defs
}
