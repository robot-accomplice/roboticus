// Code organization: test file split by responsibility (~500-line cap).
package agent

import (
	"context"
	"testing"
)

func newHydrationTestLoop() *Loop {
	return NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything(),
		LLM:     &requestCapturingCompleter{},
		Tools:   NewToolRegistry(),
		Context: NewContextBuilder(DefaultContextConfig()),
	})
}

// The A-12 regression pin at the STATE-MACHINE level (not just the boolean helper):
// a bare request_tools hydration must route the loop back to THINK (tools live) so the
// model calls the tools, never to REFLECT (tools disabled) where it could only narrate
// the hydration and finalize it.
func TestStepPersisting_BareHydrationRoutesToThink(t *testing.T) {
	loop := newHydrationTestLoop()
	session := NewSession("s", "a", "A")
	session.AddUserMessage("read the files")
	session.AddToolResult("c1", requestToolsName, "Hydrated onto your tool surface: read_file.", false)

	loop.stepPersisting(context.Background(), session)

	if loop.state != StateThinking {
		t.Fatalf("bare request_tools hydration must route to think, got state %v", loop.state)
	}
}

// The contrast case: once a real tool has run this cycle, the loop reflects normally.
func TestStepPersisting_RealToolRoutesToThink(t *testing.T) {
	loop := newHydrationTestLoop()
	session := NewSession("s", "a", "A")
	session.AddUserMessage("read the files")
	session.AddToolResult("c1", requestToolsName, "Hydrated onto your tool surface: read_file.", false)
	session.AddToolResult("c2", "read_file", "the file contents", false)

	loop.stepPersisting(context.Background(), session)

	// After a REAL tool observation the loop returns to THINK with tools live so the model can chain
	// the next tool (shaping), not reflect (tools disabled) which killed multi-step workflows. A
	// post-tool continuation brief is set so the model chains-or-finalizes.
	if loop.state != StateThinking {
		t.Fatalf("a real tool call must route to think (tools live) for chaining, got state %v", loop.state)
	}
	if session.ContinuationArtifact() == nil {
		t.Fatal("post-tool think must carry a continuation brief so the model chains or finalizes")
	}
}

// onlyRequestToolsHydratedThisCycle is the A-12 shaping predicate: when an observe cycle
// ONLY hydrated tools via request_tools (no real tool call yet), the loop must return to
// think (tools live) so the model CALLS them, instead of reflecting (tools disabled) and
// finalizing the bare-hydration narration. These cases pin exactly when that fires.
func TestOnlyRequestToolsHydratedThisCycle(t *testing.T) {
	t.Run("bare request_tools hydration forces continuation", func(t *testing.T) {
		s := NewSession("s", "a", "A")
		s.AddToolResult("c1", "request_tools", "Hydrated onto your tool surface: read_file.", false)
		if !onlyRequestToolsHydratedThisCycle(s) {
			t.Fatal("a cycle that only hydrated tools must force a think continuation")
		}
	})

	t.Run("a real tool call after hydration does NOT continue", func(t *testing.T) {
		s := NewSession("s", "a", "A")
		s.AddToolResult("c1", "request_tools", "Hydrated onto your tool surface: read_file.", false)
		s.AddToolResult("c2", "read_file", "file contents here", false)
		if onlyRequestToolsHydratedThisCycle(s) {
			t.Fatal("once a real tool ran, the loop should reflect/finalize normally, not force-continue")
		}
	})

	t.Run("no tool messages -> no continuation", func(t *testing.T) {
		s := NewSession("s", "a", "A")
		if onlyRequestToolsHydratedThisCycle(s) {
			t.Fatal("no hydration means nothing to continue for")
		}
	})

	t.Run("a committed assistant message breaks the tool run -> no continuation", func(t *testing.T) {
		s := NewSession("s", "a", "A")
		s.AddToolResult("c1", "request_tools", "Hydrated onto your tool surface: read_file.", false)
		s.AddAssistantMessageWithPhase("here is the answer", nil, "reflect")
		if onlyRequestToolsHydratedThisCycle(s) {
			t.Fatal("a trailing assistant message is not a bare-hydration observe cycle")
		}
	})

	t.Run("multiple request_tools in one cycle still continues", func(t *testing.T) {
		s := NewSession("s", "a", "A")
		s.AddToolResult("c1", "request_tools", "Hydrated onto your tool surface: read_file.", false)
		s.AddToolResult("c2", "request_tools", "Not in the catalog: bogus.", false)
		if !onlyRequestToolsHydratedThisCycle(s) {
			t.Fatal("two request_tools results (loaded + unknown) with no real call must still continue")
		}
	})
}
