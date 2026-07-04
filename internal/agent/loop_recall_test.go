// Code organization: test file split by responsibility (~500-line cap).
package agent

import (
	"context"
	"strings"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
)

func TestLoop_RequestToolsHook_HydratesSessionSelectedDefs(t *testing.T) {
	reg := NewToolRegistry()
	registerLoopTestTool(t, reg, "recall_memory")
	registerLoopTestTool(t, reg, "calendar_read")

	sess := NewSession("sess-request-tools-hook", "agent-1", "TestBot")
	sess.SetSelectedToolDefs([]llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "recall_memory"}}})

	hook := buildRequestToolsHook(context.Background(), sess, reg, nil)
	loaded, unknown := hook([]string{"calendar_read", "nope"})

	if len(loaded) != 1 || loaded[0] != "calendar_read" {
		t.Fatalf("loaded = %v, want [calendar_read]", loaded)
	}
	if len(unknown) != 1 || unknown[0] != "nope" {
		t.Fatalf("unknown = %v, want [nope]", unknown)
	}
	// session selected set now contains both, no drop:
	names := map[string]bool{}
	for _, d := range sess.SelectedToolDefs() {
		names[d.Function.Name] = true
	}
	if !names["calendar_read"] || !names["recall_memory"] {
		t.Fatalf("selected defs after hydration = %v, want recall_memory+calendar_read", sess.SelectedToolDefs())
	}
}

func TestLoop_RequestToolsHook_DeduplicatesAlreadyLoaded(t *testing.T) {
	reg := NewToolRegistry()
	registerLoopTestTool(t, reg, "recall_memory")

	sess := NewSession("sess-request-tools-dedup", "agent-1", "TestBot")
	sess.SetSelectedToolDefs([]llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "recall_memory"}}})

	hook := buildRequestToolsHook(context.Background(), sess, reg, nil)
	loaded, unknown := hook([]string{"recall_memory"})

	if len(loaded) != 1 || loaded[0] != "recall_memory" {
		t.Fatalf("loaded = %v, want [recall_memory]", loaded)
	}
	if len(unknown) != 0 {
		t.Fatalf("unknown = %v, want []", unknown)
	}
	// no duplicate added:
	if count := len(sess.SelectedToolDefs()); count != 1 {
		t.Fatalf("selected defs count = %d, want 1 (no dup)", count)
	}
}

// TestLoop_RequestToolsHook_HydratesBareMCPName verifies the hydration path
// resolves a bare MCP tool name (browser_navigate) to its registered namespaced
// form (mcp__playwright__browser_navigate) and loads it onto the surface — the
// fix for request_tools rejecting bare MCP names ("not in the catalog").
func TestLoop_RequestToolsHook_HydratesBareMCPName(t *testing.T) {
	reg := NewToolRegistry()
	registerLoopTestTool(t, reg, "mcp__playwright__browser_navigate")

	sess := NewSession("sess-request-tools-mcp", "agent-1", "TestBot")
	hook := buildRequestToolsHook(context.Background(), sess, reg, nil)
	loaded, unknown := hook([]string{"browser_navigate"})

	if len(unknown) != 0 {
		t.Fatalf("bare MCP name should resolve, unknown = %v", unknown)
	}
	if len(loaded) != 1 || loaded[0] != "mcp__playwright__browser_navigate" {
		t.Fatalf("loaded = %v, want [mcp__playwright__browser_navigate]", loaded)
	}
	found := false
	for _, d := range sess.SelectedToolDefs() {
		if d.Function.Name == "mcp__playwright__browser_navigate" {
			found = true
		}
	}
	if !found {
		t.Fatalf("selected defs must contain the namespaced tool after hydration, got %v", sess.SelectedToolDefs())
	}
}

func TestRecallMemory_EmptyArgsBackfillsQueryFromLastUser(t *testing.T) {
	session := NewSession("sess-recall-backfill", "agent-1", "TestBot")
	session.AddUserMessage("what is my seat preference?")
	out, changed := normalizeMemoryRecallArgsFromSession("recall_memory", `{}`, session)
	if !changed {
		t.Fatalf("expected backfill to fire")
	}
	if !strings.Contains(out, "seat preference") {
		t.Fatalf("query not backfilled: %q", out)
	}
}

func TestRecallMemory_BackfillSkippedWhenIDPresent(t *testing.T) {
	session := NewSession("sess-recall-id", "agent-1", "TestBot")
	session.AddUserMessage("what is my seat preference?")
	out, changed := normalizeMemoryRecallArgsFromSession("recall_memory", `{"memory_id":"sem-1"}`, session)
	if changed {
		t.Fatalf("a precise id needs no topic backfill, got changed=%v out=%q", changed, out)
	}
}

// Fail-loud guard on the empty-recall contract: the proactive-no-evidence
// synthesizer must still recognize the canonical EmptyRecallSignal. If a future
// wording change drifts the signal out of the negative-output detectors' range,
// this goes red instead of silently disabling the safe fallback.
func TestProactiveNoEvidence_ReadsRecallMemoryOutput(t *testing.T) {
	msgs := []llm.Message{{Role: "tool", Name: "recall_memory", Content: agenttools.EmptyRecallSignal}}
	out := synthesizeProactiveActionNoEvidenceResult("take proactive action using memories", msgs)
	if out == "" {
		t.Fatalf("expected a synthesized no-evidence observation for recall_memory")
	}
	if strings.Contains(out, "search_memories") {
		t.Fatalf("observation must not name the retired tool: %q", out)
	}
}

// TestLoop_RequestToolsHook_ReadOnlyRejectsWriteTool pins the ABORT finding fix: on
// a read-only-confined turn, request_tools must NOT hydrate a state-changing tool
// onto the surface (mirroring filterReadOnlyToolDefs) — otherwise the mandatory
// floor's guaranteed request_tools lets the model re-admit write tools the read-only
// filter removed. A read-only tool still hydrates.
func TestLoop_RequestToolsHook_ReadOnlyRejectsWriteTool(t *testing.T) {
	reg := NewToolRegistry()
	registerLoopTestTool(t, reg, "recall_memory") // OperationMemoryRead -> read-only
	registerLoopTestTool(t, reg, "write_file")    // OperationArtifactWrite -> NOT read-only

	sess := NewSession("sess-request-tools-readonly", "agent-1", "TestBot")
	sess.SetReadOnlyToolSurface(true)

	hook := buildRequestToolsHook(context.Background(), sess, reg, nil)
	loaded, unknown := hook([]string{"recall_memory", "write_file"})

	loadedSet := map[string]bool{}
	for _, n := range loaded {
		loadedSet[n] = true
	}
	if !loadedSet["recall_memory"] {
		t.Errorf("read-only tool recall_memory must still hydrate; loaded=%v", loaded)
	}
	if loadedSet["write_file"] {
		t.Errorf("write_file must NOT hydrate onto a read-only surface; loaded=%v", loaded)
	}
	rejected := false
	for _, n := range unknown {
		if n == "write_file" {
			rejected = true
		}
	}
	if !rejected {
		t.Errorf("write_file should be reported as not-hydrated on a read-only surface; unknown=%v", unknown)
	}
	for _, d := range sess.SelectedToolDefs() {
		if d.Function.Name == "write_file" {
			t.Error("read-only surface must not contain write_file after hydration")
		}
	}
}
