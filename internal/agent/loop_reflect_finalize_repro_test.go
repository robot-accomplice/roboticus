// Code organization: repro for the geopolitical_sitrep RCA (framework discards a
// correct reflect synthesis and ships a stale fragment). Split by responsibility.
package agent

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/llm"
)

// TestLoop_ReflectSynthesisIsReturnedNotStaleFragment reproduces the
// geopolitical_sitrep failure: the model gathers web evidence (narrating a tool
// step as an intermediate assistant message), then the reflect phase produces a
// correct synthesis. The loop must RETURN that synthesis — not the earlier
// degenerate "From <url>: <tool-echo>" narration.
func TestLoop_ReflectSynthesisIsReturnedNotStaleFragment(t *testing.T) {
	const url = "https://www.bbc.com/news/world"
	webCall := llm.ToolCall{
		ID:       "call-1",
		Type:     "function",
		Function: llm.ToolCallFunc{Name: "http_fetch", Arguments: `{"url":"` + url + `"}`},
	}
	goodSynthesis := "Geopolitical sitrep (from BBC World): a US-Iran deal has produced a fragile " +
		"quiet in Lebanon; Russia-West tensions rose after a warning-shot incident in the " +
		"English Channel; Somaliland opened a Jerusalem embassy. Source: BBC News World RSS."

	// Mirror the live trace: the think step narrates the fetch (the stale fragment
	// that must NOT ship), then the reflect step produces the good synthesis.
	mock := &mockCompleter{responses: []*llm.Response{
		{Content: "From " + url + ": Waited for 3", ToolCalls: []llm.ToolCall{webCall}},
		{Content: goodSynthesis},
	}}

	fetch := &namedTestTool{name: "http_fetch", output: "BBC World RSS: US-Iran deal; Russia warning shots; Somaliland embassy."}
	reg := NewToolRegistry()
	reg.Register(fetch)

	loop := NewLoop(LoopConfig{MaxTurns: 5, IdleThreshold: 3, LoopWindow: 3}, LoopDeps{DraftJudge: answersEverything(),
		LLM:     mock,
		Tools:   reg,
		Context: NewContextBuilder(DefaultContextConfig()),
	})

	session := NewSession("sess-geo", "agent-1", "TestBot")
	session.AddUserMessage("What's the geopolitical situation?")

	result, err := loop.Run(context.Background(), session)
	if err != nil {
		t.Fatalf("loop run: %v", err)
	}
	t.Logf("loop returned: %q", result)
	if strings.Contains(result, "Waited for 3") || strings.HasPrefix(strings.TrimSpace(result), "From "+url) {
		t.Fatalf("FRAGMENT SHIPPED: loop returned the stale tool-narration instead of the reflect synthesis: %q", result)
	}
	if !strings.Contains(result, "sitrep") {
		t.Fatalf("loop did not return the reflect synthesis: %q", result)
	}
}

// TestLoop_SynthesizeFromToolResults_RejectsRawBrowserNoise is the deterministic
// repro for the instrumented geopolitical_sitrep failure (run 7, 2026-06-17):
// the model returned empty at reflect, and the empty-response fallback dumped raw
// Playwright/browser tool output (`### Ran Playwright code … [ref=e2]`,
// `Waited for 3`) verbatim as the turn's answer. The fallback must skip machine
// noise and report the limitation honestly instead.
func TestLoop_SynthesizeFromToolResults_RejectsRawBrowserNoise(t *testing.T) {
	loop := NewLoop(LoopConfig{MaxTurns: 5, IdleThreshold: 3, LoopWindow: 3}, LoopDeps{DraftJudge: answersEverything(),
		Context: NewContextBuilder(DefaultContextConfig()),
	})
	session := NewSession("sess-geo-noise", "agent-1", "TestBot")
	session.AddUserMessage("What's the geopolitical situation?")
	// Raw Playwright/browser tool outputs: machine noise, not synthesizable prose.
	session.AddToolResult("c1", "mcp__playwright__browser_navigate",
		"### Ran Playwright code\n```js\nawait page.goto('https://www.reuters.com/world/');\n```", false)
	session.AddToolResult("c2", "mcp__playwright__browser_snapshot",
		"### Page\n- Page URL: https://www.reuters.com/world/\n### Snapshot\n```yaml\n- generic [ref=e2]:\n  - link \"Skip\"\n```", false)
	session.AddToolResult("c3", "mcp__playwright__browser_wait_for", "Waited for 3", false)

	// finalizeContent is the single terminal selector; it must reject the raw
	// machine noise and report the limitation honestly. (synthesizeFromToolResults
	// itself returns "" for all-noise evidence — the no-fabrication contract.)
	out := loop.finalizeContent(context.Background(), session)
	for _, leak := range []string{"[ref=e", "Ran Playwright", "Waited for", "page.goto"} {
		if strings.Contains(out, leak) {
			t.Fatalf("finalize shipped raw browser/playwright noise (%q): %q", leak, out)
		}
	}
	if !strings.Contains(strings.ToLower(out), "grounded answer") {
		t.Fatalf("expected honest-limitation fallback, got %q", out)
	}
	if synth := loop.synthesizeFromToolResults(session); strings.TrimSpace(synth) != "" {
		t.Fatalf("synthesizeFromToolResults must not fabricate from all-noise evidence, got %q", synth)
	}
}
