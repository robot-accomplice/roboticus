package pipeline

import (
	"encoding/json"
	"strings"
	"testing"

	"roboticus/internal/llm"
)

// toolSchemaTokens must sum the rendered schema (name + description + parameters)
// of every hydrated tool, because the chat template inlines each tool's full JSON
// schema into the system block. A precise small case pins the chars/4 contract.
func TestToolSchemaTokens_SumsRenderedSchema(t *testing.T) {
	tools := []llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{
		Name:        "abcd",                        // 4 chars
		Description: "efgh",                        // 4 chars
		Parameters:  json.RawMessage(`{"x":"yz"}`), // 10 chars
	}}}
	// 18 chars / 4 = 4.5 -> ceil 5.
	if got := toolSchemaTokens(tools); got != 5 {
		t.Fatalf("toolSchemaTokens = %d, want 5 (18 chars / 4, ceil)", got)
	}
	if got := toolSchemaTokens(nil); got != 0 {
		t.Fatalf("toolSchemaTokens(nil) = %d, want 0", got)
	}
}

// The intent: the pressure signal must SEE the tool-schema preamble, not just the
// conversation. Before this fix, classifyContextPressure was fed messages-only, so a
// turn with a modest conversation but a heavy hydrated tool set rated "low" — blind
// to exactly the turns that 400 on a small-ctx host (the tool preamble was the
// dominant ~20K term). This pins that counting the preamble flips that turn to
// "high". The tool COUNT is held below the 8/15 count thresholds so the flip is
// attributable to the token contribution alone, not the count proxy.
func TestContextPressure_CountsToolSchemaPreamble(t *testing.T) {
	bigParams := json.RawMessage(`{"type":"object","properties":{` +
		strings.Repeat(`"field":{"type":"string","description":"`+strings.Repeat("x", 300)+`"},`, 10) +
		`"end":{"type":"integer"}}}`)
	tools := make([]llm.ToolDef, 7) // 7 < 8, so the count thresholds stay quiet
	for i := range tools {
		tools[i] = llm.ToolDef{Type: "function", Function: llm.ToolFuncDef{
			Name:        "some_tool",
			Description: strings.Repeat("a verbose tool description. ", 100),
			Parameters:  bigParams,
		}}
	}

	const convoTokens = 1000 // a modest conversation, low pressure on its own
	toolTokens := toolSchemaTokens(tools)

	// The old, blind signal: messages-only with the tool COUNT below thresholds = low.
	if got := classifyContextPressure(convoTokens, len(tools)); got != "low" {
		t.Fatalf("messages-only with %d tools must classify low (count below 8/15); got %q", len(tools), got)
	}
	// The fix: the assembled estimate includes the tool preamble, so the
	// overflow-prone turn is no longer invisible to the pressure signal.
	assembled := convoTokens + toolTokens
	if got := classifyContextPressure(assembled, len(tools)); got != "high" {
		t.Fatalf("assembled estimate (convo %d + tool preamble %d = %d) must classify high; got %q",
			convoTokens, toolTokens, assembled, got)
	}
}
