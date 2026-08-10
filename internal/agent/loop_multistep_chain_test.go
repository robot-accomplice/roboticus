// Code organization: repro for the multi-step tool-chaining RCA (framework finalizes after ONE
// tool observation, so navigate->read->...->answer workflows die). Split by responsibility.
package agent

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/llm"
)

// TestLoop_MultiStepChain_ToolsLiveAfterObservation reproduces the multi-step tool-chaining RCA:
// after the FIRST tool observation the loop must return to a THINK turn with TOOLS LIVE, so a
// capable model can chain the next tool call. The prior design reflected after every tool with
// tools DISABLED (buildReflectRequest nils req.Tools), so the model could only NARRATE its next
// step; a brittle phrase-matcher (isPromissoryAssistantContent) was the SOLE path back to acting
// and it missed most phrasings, cutting multi-step workflows off after one tool. The load-bearing,
// deterministic guarantee is structural: the request the loop issues AFTER a tool result advertises
// tools. (A phase-blind mock cannot model "narrate when tools are off, call when on", so the
// structural assertion, not the mock's scripted continuation, is what pins the fix.)
func TestLoop_MultiStepChain_ToolsLiveAfterObservation(t *testing.T) {
	toolA := llm.ToolCall{ID: "a1", Type: "function", Function: llm.ToolCallFunc{Name: "read_doc", Arguments: `{}`}}
	toolB := llm.ToolCall{ID: "b1", Type: "function", Function: llm.ToolCallFunc{Name: "lookup_registry", Arguments: `{}`}}
	mock := &requestCapturingCompleter{responses: []*llm.Response{
		{Content: "Fetching the document.", ToolCalls: []llm.ToolCall{toolA}},
		// Post-observation: with LIVE tools a capable model chains the next call. The narration here
		// uses a phrasing the old promissory phrase-matcher does NOT catch, which is exactly the RCA case.
		{Content: "The document is retrieved; the remaining step is to search the registry for its id.", ToolCalls: []llm.ToolCall{toolB}},
		// Model stops calling tools -> finalization turn.
		{Content: "The registered account for that id is ACME-42."},
		// Reflect finalizer synthesis (tools disabled), the grounded final answer.
		{Content: "The registered account is ACME-42, resolved from the document id via the registry."},
	}}
	readDoc := &namedTestTool{name: "read_doc", output: "doc: account id = X-7"}
	lookup := &namedTestTool{name: "lookup_registry", output: "X-7 -> ACME-42"}
	reg := NewToolRegistry()
	reg.Register(readDoc)
	reg.Register(lookup)

	loop := NewLoop(LoopConfig{MaxTurns: 8, IdleThreshold: 4, LoopWindow: 4}, LoopDeps{DraftJudge: answersEverything(),
		LLM:     mock,
		Tools:   reg,
		Context: NewContextBuilder(DefaultContextConfig()),
	})
	session := NewSession("sess-chain", "agent-1", "TestBot")
	session.AddUserMessage("Find the registered account for the id in the document.")
	// Seed the turn tool surface as a real turn would, so think requests advertise the tools
	// (reflect explicitly nils them). Without this the surface is empty and req.Tools is 0 on every phase.
	session.SetSelectedToolDefs([]llm.ToolDef{reg.DefFor("read_doc"), reg.DefFor("lookup_registry")})

	result, err := loop.Run(context.Background(), session)
	if err != nil {
		t.Fatalf("loop run: %v", err)
	}

	// (1) The chain completed end-to-end: BOTH tools ran. The original bug finalized after read_doc,
	// so lookup_registry never ran.
	if readDoc.calls != 1 {
		t.Fatalf("read_doc must run once, ran %d", readDoc.calls)
	}
	if lookup.calls != 1 {
		t.Fatalf("multi-step chain BROKEN: the second tool (lookup_registry) never ran (calls=%d)", lookup.calls)
	}

	// (2) ROOT CAUSE: the inference the loop runs after the first tool result must advertise tools,
	// or the model can never chain. RED on the old reflect-after-tool design (req.Tools nil'd).
	postObs := firstRequestAfterToolResult(mock.requests)
	if postObs == nil {
		t.Fatal("expected a request issued after the first tool result")
	}
	if len(postObs.Tools) == 0 {
		t.Fatalf("post-observation request advertised NO tools: the model cannot chain the next tool")
	}

	// (3) A grounded final answer is returned, not an empty or promissory fragment.
	if strings.TrimSpace(result) == "" {
		t.Fatalf("empty final answer")
	}
	if strings.Contains(result, "remaining step is to search") {
		t.Fatalf("shipped a promissory fragment as the answer: %q", result)
	}
}

// firstRequestAfterToolResult returns the first captured request whose message history already
// contains a tool-result message (Role=="tool") -- i.e. the inference the loop runs after it has
// observed a tool.
func firstRequestAfterToolResult(reqs []*llm.Request) *llm.Request {
	for _, r := range reqs {
		for _, m := range r.Messages {
			if m.Role == "tool" {
				return r
			}
		}
	}
	return nil
}
