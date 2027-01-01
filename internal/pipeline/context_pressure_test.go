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
	const unknownWindow = 0  // this case pins the preamble counting, not the window scaling
	toolTokens := toolSchemaTokens(tools)

	// The old, blind signal: messages-only with the tool COUNT below thresholds = low.
	if got := classifyContextPressure(convoTokens, len(tools), unknownWindow); got != "low" {
		t.Fatalf("messages-only with %d tools must classify low (count below 8/15); got %q", len(tools), got)
	}
	// The fix: the assembled estimate includes the tool preamble, so the
	// overflow-prone turn is no longer invisible to the pressure signal.
	assembled := convoTokens + toolTokens
	if got := classifyContextPressure(assembled, len(tools), unknownWindow); got != "high" {
		t.Fatalf("assembled estimate (convo %d + tool preamble %d = %d) must classify high; got %q",
			convoTokens, toolTokens, assembled, got)
	}
}

// The intent: a token count means nothing until it is measured against the window of the route
// that will serve the turn. The same assembled estimate is comfortable on a large cloud route and
// nearly fatal on a small local host, so one absolute threshold cannot rate both. This pins that
// the SAME token count rates differently once the window is known, which is the whole claim of
// the window-relative form. The tool count is held at 0 so the rating is attributable to the
// token/window ratio alone and not to the count proxy.
//
// KOP-201. This does NOT reproduce the 549666-token overflow: that request never reached this
// function (see classifyContextPressure's comment). It pins the separate window-blindness defect.
func TestContextPressure_ScalesWithTheResolvedWindow(t *testing.T) {
	const tokens = 12000 // identical input in every case below
	const noTools = 0

	cases := []struct {
		name   string
		window int
		want   string
	}{
		// 12000 of 16384 is 73%: close enough to matter, under the 75% high mark.
		{"small local host", 16384, "medium"},
		// 12000 of 200000 is 6%: the same count is trivial on a cloud route.
		{"large cloud route", 200000, "low"},
		// 12000 of 13000 is 92%: about to overflow.
		{"nearly full window", 13000, "high"},
		// No window resolved, so the absolute thresholds decide: 12000 >= 8000.
		{"unknown window", 0, "high"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := classifyContextPressure(tokens, noTools, tc.window); got != tc.want {
				t.Fatalf("classifyContextPressure(%d, %d, %d) = %q, want %q",
					tokens, noTools, tc.window, got, tc.want)
			}
		})
	}

	// The claim this test exists to make: absolute thresholds rated all four the same.
	if classifyContextPressure(tokens, noTools, 16384) == classifyContextPressure(tokens, noTools, 200000) {
		t.Fatal("the rating must differ between a 16384-token and a 200000-token window; it is window-blind")
	}
}

// Recorded 2026-12-28 (#461): 40/40 medium/high context_pressure turns on a 65536-token
// local host were triggered solely by tools >= 8 / 15 even though assembled tokens (which
// already include toolSchemaTokens) were only 4%–21% of the window.
func TestContextPressure_KnownWindowIgnoresToolCountOverride(t *testing.T) {
	if got := classifyContextPressure(2743, 18, 65536); got != "low" {
		t.Fatalf("2743 tokens (4.2%% of 65536) with 18 tools must rate low, got %q", got)
	}
	if got := classifyContextPressure(13855, 12, 65536); got != "low" {
		t.Fatalf("13855 tokens (21.1%% of 65536) with 12 tools must rate low, got %q", got)
	}
	// Unknown window (0) still keeps the tool-count fallback.
	if got := classifyContextPressure(1000, 15, 0); got != "high" {
		t.Fatalf("unknown window with 15 tools must fall back to high, got %q", got)
	}
}
