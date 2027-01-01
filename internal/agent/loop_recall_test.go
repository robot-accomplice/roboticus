// Code organization: test file split by responsibility (~500-line cap).
package agent

import (
	"context"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/db"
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
	out2, changed2 := normalizeMemoryRecallArgsFromSession("recall_memory", `{"tool_call_id":"NOPE"}`, session)
	if changed2 {
		t.Fatalf("tool_call_id lookup must not backfill query from user prompt, got changed=%v out=%q", changed2, out2)
	}
}

func TestLoop_RecordRequestToolResultStubsCapturesCompactedStubs(t *testing.T) {
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)
	loop := &Loop{}
	stub := toolResultStub("read_file", "call-42", "success", false)
	req := &llm.Request{
		Messages: []llm.Message{
			{Role: "user", Content: "check config"},
			{Role: "tool", ToolCallID: "call-42", Name: "read_file", Content: stub},
			{Role: "tool", ToolCallID: "call-43", Name: "glob_files", Content: "README.md"},
		},
	}
	loop.recordRequestToolResultStubs(ctx, 2, req)

	var found *observerEvent
	for i := range obs.events {
		if obs.events[i].eventType == "request_tool_result_stubs" {
			found = &obs.events[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("expected request_tool_result_stubs event, got %+v", obs.events)
	}
	if got, _ := found.details["stub_count"].(int); got != 1 {
		t.Fatalf("expected stub_count=1, got %v", found.details["stub_count"])
	}
	stubs, _ := found.details["stubs"].([]map[string]any)
	if len(stubs) != 1 || stubs[0]["tool_call_id"] != "call-42" || stubs[0]["stub"] != stub {
		t.Fatalf("unexpected stubs payload: %+v", stubs)
	}
}

func TestCompactCurrentTurnToolResults_StripsWrapperIDAndRecallsRealToolCallID(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "recall-compact.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = store.Close() }()

	const (
		sessionID  = "sess-compact-recall"
		turnID     = "turn-compact-1"
		realCallID = "JGQihkbAQye59pOD7J0RrX0L5qAbYyVo"
	)
	fullPayload := "UNIQUE_PAYLOAD_TOKEN_9988 " + strings.Repeat("configuration line data\n", 120)
	ctx := context.Background()
	if _, err := store.ExecContext(ctx, `INSERT INTO sessions (id, agent_id, created_at) VALUES (?, 'agent', datetime('now'))`, sessionID); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	if _, err := store.ExecContext(ctx, `INSERT INTO turns (id, session_id, created_at) VALUES (?, ?, datetime('now'))`, turnID, sessionID); err != nil {
		t.Fatalf("seed turn: %v", err)
	}
	if err := db.NewToolsRepository(store).Record(ctx, db.ToolCallRow{
		ID:       turnID + ":" + realCallID,
		TurnID:   turnID,
		ToolName: "search_files",
		Input:    `{"query":"model"}`,
		Output:   fullPayload,
		Status:   "success",
	}); err != nil {
		t.Fatalf("seed tool call: %v", err)
	}

	wrapped := wrapUntrusted("search_files", realCallID, fullPayload)
	msgs := []llm.Message{
		{Role: "system", Content: "System"},
		{Role: "user", Content: "Read the config"},
		{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: realCallID, Type: "function", Function: llm.ToolCallFunc{Name: "search_files"}}}},
		{Role: "tool", ToolCallID: realCallID, Name: "search_files", Content: wrapped},
	}
	compacted := compactCurrentTurnToolResults(msgs, 1)
	if compacted == nil {
		t.Fatal("expected compactCurrentTurnToolResults to compact wrapped tool output")
	}
	got := compacted[3].Content
	if strings.Contains(got, "UNTRUSTED_CONTENT") {
		t.Fatalf("compacted text must strip untrusted wrapper markers/id, got: %q", got)
	}
	re := regexp.MustCompile(`tool_call_id "([^"]+)"`)
	m := re.FindStringSubmatch(got)
	if len(m) != 2 {
		t.Fatalf("compacted text must include real tool_call_id handle, got: %q", got)
	}
	if m[1] != realCallID {
		t.Fatalf("extracted id = %q, want %q", m[1], realCallID)
	}

	recall := agenttools.NewMemoryRecallTool(store)
	res, err := recall.Execute(ctx, `{"tool_call_id":"`+m[1]+`"}`, &agenttools.Context{SessionID: sessionID})
	if err != nil {
		t.Fatalf("recall execute: %v", err)
	}
	if !strings.Contains(res.Output, "UNIQUE_PAYLOAD_TOKEN_9988") {
		t.Fatalf("recall with compacted id did not return stored output; got: %q", res.Output)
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
