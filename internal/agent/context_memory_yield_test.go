package agent

import (
	"fmt"
	"strings"
	"testing"

	"roboticus/internal/llm"
)

// The recorded failure (loyd turn 7b02a385, 2026-11-26): an EA read-only inbox check on the
// 16,384-token gemma route. The frozen persona surface (21 tools, 20 frozen) cost 4,295 tokens
// against a 2,121-token tool budget and was kept whole (KOP-419). The tool catalog, the resident
// memory and the memory index were all charged in full as well. The first request held 12,108
// prompt tokens of a 12,288 budget with no tool result in it yet, so every newest tool result
// was replaced by a recall stub, every recall result was stubbed again, and the turn ended on
// the churn guard without ever reading the inbox.
//
// The KOP-419 decision says memory gives way when the frozen surface is over budget. Nothing
// made it give way. These tests hold that it does.

const inboxHead = "INBOX-HEAD: 3 unread. 1) From: ops@example.test Subject: deploy window"

// loydShapedTurn rebuilds the recorded preamble at its recorded sizes (chars at 4 per token):
// system prompt 7,540 chars, catalog 8,185, active memory 3,883, memory index 5,044, and 21
// frozen tools at 4,295 tokens. The turn then has one read_inbox call whose result is the
// evidence the model must reason from.
func loydShapedTurn(t *testing.T) (*llm.Request, *ContextBuilder) {
	t.Helper()
	cfg := DefaultContextConfig()
	cfg.ModelContextWindow = 16384
	cb := NewContextBuilder(cfg)
	cb.SetSystemPrompt(strings.Repeat("s", 7540))
	cb.SetToolCatalog("Tool catalog:\n" + strings.Repeat("c", 8170))

	var mem strings.Builder
	mem.WriteString("[Active Memory]\n")
	for i := 0; mem.Len() < 3883; i++ {
		fmt.Fprintf(&mem, "- fact %d: the operator prefers short summaries of channel traffic\n", i)
	}
	cb.SetMemory(mem.String())
	var idx strings.Builder
	idx.WriteString("[Memory Index: call recall_memory(id) for full detail, or recall_memory(topic) to search]\n")
	for i := 0; idx.Len() < 5044; i++ {
		fmt.Fprintf(&idx, "- mem-%04d: an older note about a mail thread or a channel\n", i)
	}
	cb.SetMemoryIndex(idx.String())

	var defs []llm.ToolDef
	var frozen []string
	for i := range 20 {
		n := fmt.Sprintf("persona_tool_%02d", i)
		defs = append(defs, toolDef(n, 4295*4/21))
		frozen = append(frozen, n)
	}
	defs = append(defs, toolDef("recall_memory", 4295*4/21))
	cb.SetTools(defs)
	cb.SetFrozenToolNames(frozen)

	sess := NewSession("ea-1", "agent-id", "Test")
	sess.AddUserMessage("Read-only check, do not send, move or archive anything. Read my inbox and the Slack channels, then give me a summary.")
	sess.AddAssistantMessage("Reading the inbox.", []llm.ToolCall{{
		ID:       "call-inbox",
		Function: llm.ToolCallFunc{Name: "read_inbox", Arguments: `{}`},
	}})
	sess.AddToolResult("call-inbox", "read_inbox", inboxHead+strings.Repeat(" body text", 400), false)
	return cb.BuildRequest(sess), cb
}

// The newest tool result is what the turn reasons from next. On the recorded preamble it must
// reach the model with its head intact, not as a stub that points at recall_memory: a stubbed
// result looks to the model exactly like work it still has to fetch, and it fetches forever.
func TestBuildRequest_FrozenSurfaceOverBudget_NewestEvidenceSurvives(t *testing.T) {
	req, _ := loydShapedTurn(t)

	var newest *llm.Message
	for i := range req.Messages {
		if req.Messages[i].Role == "tool" {
			newest = &req.Messages[i]
		}
	}
	if newest == nil {
		t.Fatal("the read_inbox result was dropped from the request")
	}
	if !strings.Contains(newest.Content, inboxHead) {
		t.Fatalf("the newest tool result lost its head; the model sees: %.200q", newest.Content)
	}
}

// The squeeze must land on memory, not on the frozen tools: cutting a frozen schema changes the
// rendered tool prefix and clears the KV cache (KOP-419). This is what makes the test above a
// test of the memory yield and not of a reverted freeze.
func TestBuildRequest_FrozenSurfaceOverBudget_FrozenToolsSurviveAndMemoryYields(t *testing.T) {
	req, cb := loydShapedTurn(t)

	kept := names(cb.Tools())
	for i := range 20 {
		if n := fmt.Sprintf("persona_tool_%02d", i); !kept[n] {
			t.Fatalf("frozen tool %q was evicted; the memory band must yield first", n)
		}
	}
	memChars := 0
	for _, m := range req.Messages {
		if m.ContextKind == llm.ContextKindMemory || m.ContextKind == llm.ContextKindMemoryIndex {
			memChars += len(m.Content)
		}
	}
	if memChars >= 3883+5044 {
		t.Fatalf("memory bands kept all %d chars while the preamble breached the conversation floor", memChars)
	}

	f, ok := cb.consumeMemoryYield()
	if !ok || f.YieldedTokens <= 0 {
		t.Fatalf("the memory yield left no recorded facts (Rule 13): %+v ok=%v", f, ok)
	}
}

// Control: when the preamble already leaves the conversation floor, memory is not touched. A
// yield that fires on every turn would throw away recalled context for nothing.
func TestYieldMemoryToConversationFloor_NoDeficitLeavesMemoryWhole(t *testing.T) {
	cb := NewContextBuilder(ContextConfig{CharsPerToken: 4})
	st := &buildState{budget: 12288, sysTokCount: 2000, memTokCount: 1000, toolTokCount: 3000}
	bands := []llm.Message{{Role: "system", Content: strings.Repeat("m", 4000), ContextKind: llm.ContextKindMemory}}

	out := cb.yieldMemoryToConversationFloor(st, bands)

	if len(out) != 1 || out[0].Content != bands[0].Content || st.memTokCount != 1000 {
		t.Fatalf("memory changed with no deficit: mem=%d bands=%d", st.memTokCount, len(out))
	}
	if _, ok := cb.consumeMemoryYield(); ok {
		t.Fatal("a no-op yield recorded facts")
	}
}

// KOP-398. Within one turn every model call must extend the previous prompt, never rewrite it:
// the local llama.cpp server re-reads from token 0 on a partial prefix match (40-72 s per call
// on loyd). Recorded cause (turn aa23d4e9): the overlay grew between two calls, the deficit
// grew with it, and the memory index yielded 1,425 tokens on one call and the whole band on the
// next, so message 2 changed mid-turn. The yield must be decided once per turn and reused.
func TestYieldMemoryToConversationFloor_GrowingDeficitInOneTurn_BandBytesStayFixed(t *testing.T) {
	cb := NewContextBuilder(ContextConfig{CharsPerToken: 4})
	idx := "[Memory Index]\n" + strings.Repeat("- mem-0001: an older note about a mail thread\n", 100)
	band := func() []llm.Message {
		return []llm.Message{{Role: "system", Content: idx, ContextKind: llm.ContextKindMemoryIndex}}
	}
	memTok := cb.estimateTokens(idx)

	first := &buildState{budget: 12288, sysTokCount: 5500, memTokCount: memTok, toolTokCount: 3000}
	out1 := cb.yieldMemoryToConversationFloor(first, band())
	if _, ok := cb.consumeMemoryYield(); !ok {
		t.Fatal("setup: the first call must yield, or the test checks nothing")
	}

	// The second call of the same turn: request_tools hydrated more schemas.
	second := &buildState{budget: 12288, sysTokCount: 5500, memTokCount: memTok, toolTokCount: 3600}
	out2 := cb.yieldMemoryToConversationFloor(second, band())

	if len(out1) != len(out2) || (len(out1) == 1 && out1[0].Content != out2[0].Content) {
		t.Fatalf("the memory index band changed inside one turn (prefix cache miss): %d -> %d bands", len(out1), len(out2))
	}
	if first.memTokCount != second.memTokCount {
		t.Fatalf("the reused band was charged differently: %d vs %d", first.memTokCount, second.memTokCount)
	}
	f, ok := cb.consumeMemoryYield()
	if !ok || !f.Frozen || f.Residual <= 0 {
		t.Fatalf("the reuse and the extra deficit it leaves to history must be recorded (Rule 13): %+v ok=%v", f, ok)
	}
}

// Control: when retrieval returns different bands, the yield is decided again. Reuse is keyed
// on the inputs, not on the turn, so new retrieval content is never hidden behind a stale cut.
func TestYieldMemoryToConversationFloor_NewBandInputs_Recomputed(t *testing.T) {
	cb := NewContextBuilder(ContextConfig{CharsPerToken: 4})
	mk := func(s string) []llm.Message {
		return []llm.Message{{Role: "system", Content: s, ContextKind: llm.ContextKindMemory}}
	}
	a := "[Active Memory]\n" + strings.Repeat("- fact a: short summaries\n", 200)
	b := "[Active Memory]\n" + strings.Repeat("- fact b: long summaries\n", 200)
	cb.yieldMemoryToConversationFloor(&buildState{budget: 12288, sysTokCount: 5500, memTokCount: cb.estimateTokens(a), toolTokCount: 3000}, mk(a))
	out := cb.yieldMemoryToConversationFloor(&buildState{budget: 12288, sysTokCount: 5500, memTokCount: cb.estimateTokens(b), toolTokCount: 3000}, mk(b))
	if len(out) == 1 && !strings.Contains(out[0].Content, "fact b") {
		t.Fatalf("new band inputs were answered with the previous cut: %.80q", out[0].Content)
	}
}
