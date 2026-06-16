// Code organization: test file split by responsibility (~500-line cap).
package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"roboticus/internal/agent/policy"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/llm"
)

func TestLoop_SuppressesReplayOfSuccessfulSideEffectingToolCalls(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{
				Model:    "kimi-k2-turbo-preview",
				Provider: "moonshot",
				ToolCalls: []llm.ToolCall{{
					ID:   "call-1",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "obsidian_write",
						Arguments: `{"path":"note.md","content":"# test"}`,
					},
				}},
			},
			{
				Model:    "kimi-k2-turbo-preview",
				Provider: "moonshot",
				ToolCalls: []llm.ToolCall{{
					ID:   "call-2",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "obsidian_write",
						Arguments: `{"path":"note.md","content":"# test"}`,
					},
				}},
			},
			{Model: "kimi-k2-turbo-preview", Provider: "moonshot", Content: "Done."},
		},
	}
	reg := NewToolRegistry()
	tool := &replayProtectedTestTool{}
	reg.Register(tool)
	recorder := &recordingToolCallRecorder{}
	deps := LoopDeps{
		LLM:      mock,
		Tools:    reg,
		Recorder: recorder,
		Context:  NewContextBuilder(DefaultContextConfig()),
	}
	loop := NewLoop(DefaultLoopConfig(), deps)

	session := NewSession("sess-1", "agent-1", "TestBot")
	session.AddUserMessage("write the note")
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(core.WithTurnID(context.Background(), "turn-replay"), obs)

	result, err := loop.Run(ctx, session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != "Done." {
		t.Fatalf("result = %q, want Done.", result)
	}
	if tool.calls != 1 {
		t.Fatalf("tool Execute called %d times, want 1", tool.calls)
	}
	if len(recorder.records) != 2 {
		t.Fatalf("records = %d, want 2", len(recorder.records))
	}
	if recorder.records[0].Status != "success" {
		t.Fatalf("first record status = %q, want success", recorder.records[0].Status)
	}
	if recorder.records[1].Status != "suppressed_replay" {
		t.Fatalf("second record status = %q, want suppressed_replay", recorder.records[1].Status)
	}
	if got := obs.summary["replay_suppression_count"]; got != 1 {
		t.Fatalf("replay_suppression_count = %v, want 1", got)
	}
	found := false
	for _, ev := range obs.events {
		if ev.eventType == "tool_call_replay_suppressed" {
			found = true
			if got := ev.details["tool_name"]; got != "obsidian_write" {
				t.Fatalf("tool_name = %v", got)
			}
			if got := ev.details["prior_success_count"]; got != 1 {
				t.Fatalf("prior_success_count = %v, want 1", got)
			}
		}
	}
	if !found {
		t.Fatal("expected tool_call_replay_suppressed event")
	}
}

func TestLoop_ExecutesTextFallbackToolCallThroughCanonicalPath(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{
				Model:    "gemma3",
				Provider: "ollama",
				Content:  "```json\n{\"tool_call\":{\"name\":\"recall_memory\",\"params\":{}}}\n```",
			},
			{Model: "gemma3", Provider: "ollama", Content: "Found release checklist notes."},
		},
	}
	reg := NewToolRegistry()
	tool := &readOnlySearchTool{}
	reg.Register(tool)
	recorder := &recordingToolCallRecorder{}
	contextBuilder := NewContextBuilder(DefaultContextConfig())
	contextBuilder.SetTools([]llm.ToolDef{{
		Type: "function",
		Function: llm.ToolFuncDef{
			Name:        "recall_memory",
			Description: "Search memories",
			Parameters:  json.RawMessage(`{"type":"object"}`),
		},
	}})
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:      mock,
		Tools:    reg,
		Recorder: recorder,
		Context:  contextBuilder,
	})

	session := NewSession("sess-1", "agent-1", "TestBot")
	session.SetSelectedToolDefs([]llm.ToolDef{{
		Type: "function",
		Function: llm.ToolFuncDef{
			Name:        "recall_memory",
			Description: "Search memories",
			Parameters:  json.RawMessage(`{"type":"object"}`),
		},
	}})
	session.AddUserMessage("review your memories for something proactive")
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(core.WithTurnID(context.Background(), "turn-text-fallback-tool"), obs)

	result, err := loop.Run(ctx, session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != "Found release checklist notes." {
		t.Fatalf("result = %q", result)
	}
	if tool.calls != 1 {
		t.Fatalf("tool Execute called %d times, want 1", tool.calls)
	}
	if !strings.Contains(tool.lastArgs, "review your memories for something proactive") {
		t.Fatalf("tool args = %q, want query normalized from current user request", tool.lastArgs)
	}
	if len(recorder.records) != 1 || recorder.records[0].ToolName != "recall_memory" {
		t.Fatalf("expected one recorded recall_memory call, got %+v", recorder.records)
	}
	found := false
	for _, ev := range obs.events {
		if ev.eventType == "text_fallback_tool_call_parsed" {
			found = true
			if got := ev.details["tool_name"]; got != "recall_memory" {
				t.Fatalf("tool_name = %v, want recall_memory", got)
			}
			if got := ev.details["selected"]; got != true {
				t.Fatalf("selected = %v, want true", got)
			}
		}
	}
	if !found {
		t.Fatal("expected text_fallback_tool_call_parsed event")
	}
}

func TestLoop_SuppressesReplayOfSuccessfulSideEffectingToolCallsByProtectedResource(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{
				Model:    "kimi-k2-turbo-preview",
				Provider: "moonshot",
				ToolCalls: []llm.ToolCall{{
					ID:   "call-1",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "obsidian_write",
						Arguments: `{"path":"note.md","content":"# first"}`,
					},
				}},
			},
			{
				Model:    "kimi-k2-turbo-preview",
				Provider: "moonshot",
				ToolCalls: []llm.ToolCall{{
					ID:   "call-2",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "obsidian_write",
						Arguments: `{"path":"note.md","content":"# second"}`,
					},
				}},
			},
			{Model: "kimi-k2-turbo-preview", Provider: "moonshot", Content: "Done."},
		},
	}
	reg := NewToolRegistry()
	tool := &replayProtectedTestTool{}
	reg.Register(tool)
	recorder := &recordingToolCallRecorder{}
	deps := LoopDeps{
		LLM:      mock,
		Tools:    reg,
		Recorder: recorder,
		Context:  NewContextBuilder(DefaultContextConfig()),
	}
	loop := NewLoop(DefaultLoopConfig(), deps)

	session := NewSession("sess-1", "agent-1", "TestBot")
	session.AddUserMessage("write and then rewrite the note")
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(core.WithTurnID(context.Background(), "turn-replay-resource"), obs)

	result, err := loop.Run(ctx, session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != "Done." {
		t.Fatalf("result = %q, want Done.", result)
	}
	if tool.calls != 1 {
		t.Fatalf("tool Execute called %d times, want 1", tool.calls)
	}
	if len(recorder.records) != 2 {
		t.Fatalf("records = %d, want 2", len(recorder.records))
	}
	if recorder.records[1].Status != "suppressed_replay" {
		t.Fatalf("second record status = %q, want suppressed_replay", recorder.records[1].Status)
	}
	found := false
	for _, ev := range obs.events {
		if ev.eventType == "tool_call_replay_suppressed" {
			found = true
			if got := ev.details["protected_resource"]; got != "note.md" {
				t.Fatalf("protected_resource = %v, want note.md", got)
			}
		}
	}
	if !found {
		t.Fatal("expected tool_call_replay_suppressed event")
	}
}

func TestLoop_SuppressesReplayFromSessionHistoryAcrossFreshLoop(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{
				Model:    "kimi-k2-turbo-preview",
				Provider: "moonshot",
				ToolCalls: []llm.ToolCall{{
					ID:   "call-2",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "obsidian_write",
						Arguments: `{"path":"note.md","content":"# second"}`,
					},
				}},
			},
			{Model: "kimi-k2-turbo-preview", Provider: "moonshot", Content: "Done."},
		},
	}
	reg := NewToolRegistry()
	tool := &replayProtectedTestTool{}
	reg.Register(tool)
	recorder := &recordingToolCallRecorder{}
	deps := LoopDeps{
		LLM:      mock,
		Tools:    reg,
		Recorder: recorder,
		Context:  NewContextBuilder(DefaultContextConfig()),
	}
	loop := NewLoop(DefaultLoopConfig(), deps)

	session := NewSession("sess-1", "agent-1", "TestBot")
	session.AddUserMessage("write the note")
	session.AddAssistantMessage("", []llm.ToolCall{{
		ID:   "call-1",
		Type: "function",
		Function: llm.ToolCallFunc{
			Name:      "obsidian_write",
			Arguments: `{"path":"note.md","content":"# first"}`,
		},
	}})
	proof := agenttools.NewArtifactProof("obsidian_note", "note.md", "# first", false)
	session.AddToolResultWithMetadata("call-1", "obsidian_write", proof.Output(), proof.Metadata(), false)
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(core.WithTurnID(context.Background(), "turn-replay-history"), obs)

	result, err := loop.Run(ctx, session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != "Done." {
		t.Fatalf("result = %q, want Done.", result)
	}
	if tool.calls != 0 {
		t.Fatalf("tool Execute called %d times, want 0 because replay should be suppressed from history", tool.calls)
	}
	if len(recorder.records) == 0 || recorder.records[0].Status != "suppressed_replay" {
		t.Fatalf("expected suppressed_replay record, got %+v", recorder.records)
	}
}

// TestLoop_ApprovalManagerBlocksToolBeforeRegistry verifies the v1.0.8
// wiring: when ApprovalManager.ClassifyTool reports ToolBlocked, the
// loop must short-circuit BEFORE dispatching to the tool registry,
// emit a `tool_call_blocked_by_approval` observer event, and never
// invoke the underlying tool.
func TestLoop_ApprovalManagerBlocksToolBeforeRegistry(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{
				Model:    "kimi-k2-turbo-preview",
				Provider: "moonshot",
				ToolCalls: []llm.ToolCall{{
					ID:   "call-blocked",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "bash",
						Arguments: `{"command":"echo hi"}`,
					},
				}},
			},
			{Model: "kimi-k2-turbo-preview", Provider: "moonshot", Content: "Halted."},
		},
	}
	reg := NewToolRegistry()
	bash := &bashTestTool{}
	reg.Register(bash)
	recorder := &recordingToolCallRecorder{}
	approvals := policy.NewApprovalManager(policy.ApprovalsConfig{
		Enabled:      true,
		BlockedTools: []string{"bash"},
	})
	deps := LoopDeps{
		LLM:       mock,
		Tools:     reg,
		Recorder:  recorder,
		Approvals: approvals,
		Context:   NewContextBuilder(DefaultContextConfig()),
	}
	loop := NewLoop(DefaultLoopConfig(), deps)

	sess := NewSession("sess-blocked", "agent-1", "TestBot")
	sess.SetSelectedToolDefs([]llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "bash"}},
	})
	sess.AddUserMessage("run a command")
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(core.WithTurnID(context.Background(), "turn-blocked"), obs)

	result, err := loop.Run(ctx, sess)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != "Halted." {
		t.Fatalf("result = %q, want Halted.", result)
	}
	if bash.calls != 0 {
		t.Fatalf("bash invoked %d times despite block, want 0", bash.calls)
	}
	found := false
	for _, ev := range obs.events {
		if ev.eventType == "tool_call_blocked_by_approval" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected tool_call_blocked_by_approval event, got %+v", obs.events)
	}
}

// TestLoop_ApprovalManagerGatedToolStillExecutes verifies the
// transitional gating contract: until the human-in-the-loop approval
// path is wired through the API layer, gated tools execute with a
// warning observer event so operators can see the call in audit logs.
func TestLoop_ApprovalManagerGatedToolStillExecutes(t *testing.T) {
	mock := &mockCompleter{
		responses: []*llm.Response{
			{
				Model:    "kimi-k2-turbo-preview",
				Provider: "moonshot",
				ToolCalls: []llm.ToolCall{{
					ID:   "call-gated",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "bash",
						Arguments: `{"command":"echo hi"}`,
					},
				}},
			},
			{Model: "kimi-k2-turbo-preview", Provider: "moonshot", Content: "ok"},
		},
	}
	reg := NewToolRegistry()
	bash := &bashTestTool{}
	reg.Register(bash)
	approvals := policy.NewApprovalManager(policy.ApprovalsConfig{
		Enabled:    true,
		GatedTools: []string{"bash"},
	})
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{
		LLM:       mock,
		Tools:     reg,
		Approvals: approvals,
		Context:   NewContextBuilder(DefaultContextConfig()),
	})

	sess := NewSession("sess-gated", "agent-1", "TestBot")
	sess.SetSelectedToolDefs([]llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "bash"}},
	})
	sess.AddUserMessage("run a command")
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(core.WithTurnID(context.Background(), "turn-gated"), obs)

	if _, err := loop.Run(ctx, sess); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if bash.calls != 1 {
		t.Fatalf("gated tool calls = %d, want 1", bash.calls)
	}
	found := false
	for _, ev := range obs.events {
		if ev.eventType == "tool_call_gated" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected tool_call_gated event, got %+v", obs.events)
	}
}
