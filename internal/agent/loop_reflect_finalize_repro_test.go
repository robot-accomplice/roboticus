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

	loop := NewLoop(LoopConfig{MaxTurns: 5, IdleThreshold: 3, LoopWindow: 3}, LoopDeps{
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
