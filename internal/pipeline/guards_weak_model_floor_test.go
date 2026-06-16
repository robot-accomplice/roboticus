package pipeline

import (
	"strings"
	"testing"

	agenttools "roboticus/internal/agent/tools"
)

func webRequiredCtx(toolResults []ToolResultEntry) *GuardContext {
	return &GuardContext{
		RequiredActionEvidence: []string{string(agenttools.OperationWebRead)},
		ToolResults:            toolResults,
	}
}

// successfulWebToolResult is a tool result that does NOT signal failure.
func successfulWebToolResult() ToolResultEntry {
	return ToolResultEntry{
		ToolName: "http_fetch",
		Output:   "Source URL: https://example.com\nHTTP 200 200 OK\n<title>Example</title>",
	}
}

// --- MUST NOT FIRE -----------------------------------------------------------

func TestWeakModelFloor_NoRequiredAction_Passes(t *testing.T) {
	g := &WeakModelFloorGuard{}
	r := g.CheckWithContext("The service is up and running.", &GuardContext{})
	if !r.Passed {
		t.Fatalf("must not fire when no tool was required: %+v", r)
	}
}

func TestWeakModelFloor_ToolSucceeded_Passes(t *testing.T) {
	// Strong-model path: a tool ran, so the evidence/truth guards own correctness.
	g := &WeakModelFloorGuard{}
	r := g.CheckWithContext("The page title is Example.", webRequiredCtx([]ToolResultEntry{successfulWebToolResult()}))
	if !r.Passed {
		t.Fatalf("must not fire when a tool succeeded: %+v", r)
	}
}

func TestWeakModelFloor_GenuineRuntimeBlocker_Passes(t *testing.T) {
	// A genuine honest blocker citing a real runtime cause must be preserved.
	g := &WeakModelFloorGuard{}
	for _, honest := range []string{
		"I couldn't open the link — no web search provider is configured.",
		"I couldn't reach the source; the request was blocked by policy.",
		"I can't look this up — there's no source link and the tool isn't available.",
	} {
		r := g.CheckWithContext(honest, webRequiredCtx(nil))
		if !r.Passed {
			t.Fatalf("must preserve a genuine runtime blocker %q: %+v", honest, r)
		}
	}
}

func TestWeakModelFloor_ClarifyingQuestion_Passes(t *testing.T) {
	g := &WeakModelFloorGuard{}
	r := g.CheckWithContext("Which URL did you want me to open?", webRequiredCtx(nil))
	if !r.Passed {
		t.Fatalf("must not fire on a clarifying question: %+v", r)
	}
}

func TestWeakModelFloor_EmptyContent_Passes(t *testing.T) {
	g := &WeakModelFloorGuard{}
	r := g.CheckWithContext("   ", webRequiredCtx(nil))
	if !r.Passed {
		t.Fatalf("empty content is owned by empty_response: %+v", r)
	}
}

// --- MUST FIRE (convert to honest blocker) -----------------------------------

func TestWeakModelFloor_ConfidentConfabulation_Fires(t *testing.T) {
	// Tool required, none ran, model confidently answers anyway — ungrounded.
	g := &WeakModelFloorGuard{}
	r := g.CheckWithContext("The page reports the service is up and operating normally.", webRequiredCtx(nil))
	if r.Passed {
		t.Fatal("must fire on a confident confabulation with no tool evidence")
	}
	if r.Verdict != GuardRewritten || strings.TrimSpace(r.Content) == "" {
		t.Fatalf("must rewrite to an honest blocker, got %+v", r)
	}
	if !strings.Contains(strings.ToLower(r.Content), "couldn't complete") {
		t.Fatalf("rewritten content should be an honest blocker, got %q", r.Content)
	}
}

func TestWeakModelFloor_FalseDenialFabricatedReason_Fires(t *testing.T) {
	// The recorded phi4-mini failure: a false capability denial with a fabricated,
	// content-based reason and tool_call_count=0. It looks like a blocker but cites
	// no runtime cause, so it must be converted to an honest blocker.
	g := &WeakModelFloorGuard{}
	r := g.CheckWithContext("The link appears invalid and can't be opened if it isn't from Google.", webRequiredCtx(nil))
	if r.Passed {
		t.Fatal("must fire on a fabricated-reason false denial with no tool evidence")
	}
	if r.Verdict != GuardRewritten {
		t.Fatalf("must rewrite, got verdict %v", r.Verdict)
	}
}

func TestWeakModelFloor_TrailingProgressPreface_Fires(t *testing.T) {
	// The recorded proactive_action_liveness failure: a progress preface that
	// trails off without delivering (silent death after preface).
	g := &WeakModelFloorGuard{}
	ctx := &GuardContext{RequiredActionEvidence: []string{string(agenttools.OperationMemoryRead)}}
	r := g.CheckWithContext("To proceed with reviewing my memories, I will start by examining the relevant records.", ctx)
	if r.Passed {
		t.Fatal("must fire on a trailing progress preface with no tool evidence")
	}
	if !strings.Contains(strings.ToLower(r.Content), "couldn't complete") {
		t.Fatalf("must rewrite to an honest blocker, got %q", r.Content)
	}
}

// The guard is wired into the full chain as the last/backstop guard.
func TestWeakModelFloor_RegisteredLastInFullChain(t *testing.T) {
	chain := NewDefaultGuardRegistry().Chain(GuardSetFull)
	names := chain.GuardNamesForTest()
	if len(names) == 0 || names[len(names)-1] != "weak_model_floor" {
		t.Fatalf("weak_model_floor must be the last guard in the full chain, got %v", names)
	}
}
