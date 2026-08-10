// Code organization: test file split by responsibility (~500-line cap).
package agent

import (
	"context"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// TestBlockToolNotOnSurface_SignalsWidenForRealRegisteredTool is the RED-first
// repro for the GENERAL tool-surface starvation case. The model deliberately
// calls a REAL registered tool (obsidian_write) that the embedding-pruned
// selected surface dropped. Before the fix the loop hard-blocked it with no
// cross-layer signal, so the pipeline could never widen the envelope and retry —
// the model stayed starved (881 production blocks). After the fix the block
// records the off-surface real-tool signal on the session so the pipeline's
// guard-retry loop can drive the design's Expanded() widening retry.
func TestBlockToolNotOnSurface_SignalsWidenForRealRegisteredTool(t *testing.T) {
	reg := NewToolRegistry()
	reg.Register(&replayProtectedTestTool{}) // registers "obsidian_write"
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything(), Tools: reg})

	session := NewSession("sess-real-block", "agent-1", "TestBot")
	// Selected surface deliberately EXCLUDES obsidian_write (it was pruned).
	session.SetSelectedToolDefs([]llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "list_directory"}},
	})

	tc := llm.ToolCall{
		ID:       "call-1",
		Type:     "function",
		Function: llm.ToolCallFunc{Name: "obsidian_write", Arguments: `{"path":"n.md"}`},
	}
	ctx := core.WithTurnID(context.Background(), "turn-real-block")

	if !loop.blockToolNotOnSurface(ctx, session, tc, "obsidian_write") {
		t.Fatal("a tool off the selected surface must be blocked")
	}
	if !session.ConsumeOffSurfaceRealToolBlocked() {
		t.Fatal("blocking a REAL registered off-surface tool must signal the pipeline to widen+retry; got no signal")
	}
}

// TestBlockToolNotOnSurface_DoesNotSignalForUnknownTool pins the scope: an
// unknown / spurious tool call (not registered) is still blocked but must NOT
// arm the widening signal — widening cannot rescue a tool that does not exist, so
// the spurious call keeps only the plain block + available-tools enumeration.
func TestBlockToolNotOnSurface_DoesNotSignalForUnknownTool(t *testing.T) {
	reg := NewToolRegistry() // empty: "ghost_tool" is unknown
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything(), Tools: reg})

	session := NewSession("sess-unknown-block", "agent-1", "TestBot")
	session.SetSelectedToolDefs([]llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "list_directory"}},
	})

	tc := llm.ToolCall{
		ID:       "call-2",
		Type:     "function",
		Function: llm.ToolCallFunc{Name: "ghost_tool"},
	}
	ctx := core.WithTurnID(context.Background(), "turn-unknown-block")

	if !loop.blockToolNotOnSurface(ctx, session, tc, "ghost_tool") {
		t.Fatal("an unknown tool off the selected surface must still be blocked")
	}
	if session.ConsumeOffSurfaceRealToolBlocked() {
		t.Fatal("an unknown/spurious tool must NOT arm the widening signal")
	}
}

// TestBlockToolNotOnSurface_AutoHydratesCatalogTool pins the v1.3.10 fix: a real
// registered tool that is in the CATALOG band (hydratable via request_tools) but that
// the model called DIRECTLY without hydrating is auto-surfaced and allowed to proceed
// — NOT blocked. This is what a weak local model needs (Duncan session: read_inbox /
// obsidian_write were dead-ended on the two-step hydration ceremony and the block was
// narrated as a capability denial). Downstream enforceToolPolicy still runs, so nothing
// is granted that authority/risk would deny.
func TestBlockToolNotOnSurface_AutoHydratesCatalogTool(t *testing.T) {
	reg := NewToolRegistry()
	reg.Register(&replayProtectedTestTool{}) // registers "obsidian_write"
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything(), Tools: reg})

	session := NewSession("sess-catalog", "agent-1", "TestBot")
	session.SetSelectedToolDefs([]llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "list_directory"}},
	})
	// obsidian_write is in the catalog band (discoverable/hydratable), just not on the
	// pre-selected surface — the model called it directly.
	session.SetCatalogToolNames([]string{"obsidian_write"})

	tc := llm.ToolCall{
		ID:       "call-3",
		Type:     "function",
		Function: llm.ToolCallFunc{Name: "obsidian_write", Arguments: `{"path":"n.md"}`},
	}
	ctx := core.WithTurnID(context.Background(), "turn-catalog-hydrate")

	if loop.blockToolNotOnSurface(ctx, session, tc, "obsidian_write") {
		t.Fatal("a catalog tool called directly must auto-hydrate and proceed, not block")
	}
	if !toolAllowedForTurnSurface(session, "obsidian_write") {
		t.Fatal("auto-hydrated catalog tool must be added to the selected surface for the rest of the turn")
	}
	if session.ConsumeOffSurfaceRealToolBlocked() {
		t.Fatal("auto-hydrate proceeds this turn; it must NOT arm the envelope-widen retry signal")
	}
}
