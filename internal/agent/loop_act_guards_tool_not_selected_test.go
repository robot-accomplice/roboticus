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
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{Tools: reg})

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
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{Tools: reg})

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
