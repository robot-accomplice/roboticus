// Code organization: test file split by responsibility (~500-line cap).
package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
)

func TestLoop_ReflectPreservesChatHistory(t *testing.T) {
	contextBuilder := NewContextBuilder(DefaultContextConfig())
	contextBuilder.SetTools([]llm.ToolDef{{
		Type: "function",
		Function: llm.ToolFuncDef{
			Name:        "echo",
			Description: "echo test tool",
			Parameters:  json.RawMessage(`{"type":"object"}`),
		},
	}})

	mock := &requestCapturingCompleter{
		responses: []*llm.Response{
			{
				ToolCalls: []llm.ToolCall{{
					ID:   "call-1",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "echo",
						Arguments: `{"message":"test"}`,
					},
				}},
			},
			{Content: "Reflection finalized."},
		},
	}
	reg := NewToolRegistry()
	reg.Register(&testTool{})
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything(),
		LLM:     mock,
		Tools:   reg,
		Context: contextBuilder,
	})

	session := NewSession("sess-reflect-history", "agent-1", "TestBot")
	session.AddUserMessage("run echo and reflect")

	_, err := loop.Run(context.Background(), session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(mock.requests) < 2 {
		t.Fatalf("requests = %d, want >= 2", len(mock.requests))
	}
	refReq := mock.requests[1]
	var sawUser, sawAssistantTool, sawTool bool
	for _, msg := range refReq.Messages {
		switch msg.Role {
		case "user":
			if strings.Contains(msg.Content, "run echo and reflect") {
				sawUser = true
			}
		case "assistant":
			if len(msg.ToolCalls) > 0 {
				sawAssistantTool = true
			}
		case "tool":
			if strings.Contains(msg.Content, "hello") {
				sawTool = true
			}
		}
	}
	if !sawUser {
		t.Fatal("reflect request missing original user turn (R-AGENT-195)")
	}
	if !sawAssistantTool {
		t.Fatal("reflect request missing assistant tool-call message from history (R-AGENT-195)")
	}
	if !sawTool {
		t.Fatal("reflect request missing tool result message from history (R-AGENT-195)")
	}
}

func TestLoop_ReflectPreservesWorkingMemoryContext(t *testing.T) {
	contextBuilder := NewContextBuilder(DefaultContextConfig())
	contextBuilder.SetMemory("[Active Memory]\n\n[Working State]\n- durable task: audit skill use regression")
	contextBuilder.SetMemoryIndex("[Memory Index]\n- recall_memory(\"skill-regression\")")
	contextBuilder.SetTools([]llm.ToolDef{{
		Type: "function",
		Function: llm.ToolFuncDef{
			Name:        "echo",
			Description: "echo test tool",
			Parameters:  json.RawMessage(`{"type":"object"}`),
		},
	}})

	mock := &requestCapturingCompleter{
		responses: []*llm.Response{
			{
				ToolCalls: []llm.ToolCall{{
					ID:   "call-1",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "echo",
						Arguments: `{"message":"test"}`,
					},
				}},
			},
			{Content: "Reflection finalized with memory intact."},
		},
	}
	reg := NewToolRegistry()
	reg.Register(&testTool{})
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything(),
		LLM:     mock,
		Tools:   reg,
		Context: contextBuilder,
	})

	session := NewSession("sess-reflect-memory", "agent-1", "TestBot")
	session.AddUserMessage("run echo and keep our working memory")

	if _, err := loop.Run(context.Background(), session); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(mock.requests) < 2 {
		t.Fatalf("requests = %d, want >= 2", len(mock.requests))
	}
	// Post-fix: the post-tool request is a THINK continuation (tools live), not a reflect finalizer,
	// so it carries the CONTINUATION overlay. Working-memory context must still precede it.
	assertRequestContainsOrderedSystemContext(t, mock.requests[1], "[Working State]", "[Memory Index]", "CONTINUATION INSTRUCTION")
}

func TestLoop_ContinuationPreservesChatHistory(t *testing.T) {
	contextBuilder := NewContextBuilder(DefaultContextConfig())
	contextBuilder.SetTools([]llm.ToolDef{{
		Type: "function",
		Function: llm.ToolFuncDef{
			Name:        "echo",
			Description: "echo test tool",
			Parameters:  json.RawMessage(`{"type":"object"}`),
		},
	}})

	mock := &requestCapturingCompleter{
		responses: []*llm.Response{
			{
				ToolCalls: []llm.ToolCall{{
					ID:   "call-1",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "echo",
						Arguments: `{"message":"test"}`,
					},
				}},
			},
			{Content: "CONTINUE_EXECUTION\nNeed another step."},
			{Content: "Finished after continuation."},
		},
	}
	reg := NewToolRegistry()
	reg.Register(&testTool{})
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything(),
		LLM:     mock,
		Tools:   reg,
		Context: contextBuilder,
	})

	session := NewSession("sess-continuation-history", "agent-1", "TestBot")
	session.AddUserMessage("perform the task")

	_, err := loop.Run(context.Background(), session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(mock.requests) < 3 {
		t.Fatalf("requests = %d, want >= 3", len(mock.requests))
	}
	contReq := mock.requests[2]
	var sawUser, sawAssistantTool, sawTool bool
	for _, msg := range contReq.Messages {
		switch msg.Role {
		case "user":
			if strings.Contains(msg.Content, "perform the task") {
				sawUser = true
			}
		case "assistant":
			if len(msg.ToolCalls) > 0 {
				sawAssistantTool = true
			}
		case "tool":
			if strings.Contains(msg.Content, "hello") {
				sawTool = true
			}
		}
	}
	if !sawUser || !sawAssistantTool || !sawTool {
		t.Fatalf("continuation request missing history: user=%v assistant_tool=%v tool=%v (R-AGENT-196)", sawUser, sawAssistantTool, sawTool)
	}
}

func TestLoop_ContinuationPreservesWorkingMemoryContext(t *testing.T) {
	contextBuilder := NewContextBuilder(DefaultContextConfig())
	contextBuilder.SetMemory("[Active Memory]\n\n[Working State]\n- durable task: continue after reflection")
	contextBuilder.SetMemoryIndex("[Memory Index]\n- recall_memory(\"continuation-regression\")")
	contextBuilder.SetTools([]llm.ToolDef{{
		Type: "function",
		Function: llm.ToolFuncDef{
			Name:        "echo",
			Description: "echo test tool",
			Parameters:  json.RawMessage(`{"type":"object"}`),
		},
	}})

	mock := &requestCapturingCompleter{
		responses: []*llm.Response{
			{
				ToolCalls: []llm.ToolCall{{
					ID:   "call-1",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "echo",
						Arguments: `{"message":"test"}`,
					},
				}},
			},
			{Content: "CONTINUE_EXECUTION\nNeed one more bounded pass."},
			{Content: "Finished after continuation with memory intact."},
		},
	}
	reg := NewToolRegistry()
	reg.Register(&testTool{})
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything(),
		LLM:     mock,
		Tools:   reg,
		Context: contextBuilder,
	})

	session := NewSession("sess-continuation-memory", "agent-1", "TestBot")
	session.AddUserMessage("perform the task and preserve memory")

	if _, err := loop.Run(context.Background(), session); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(mock.requests) < 3 {
		t.Fatalf("requests = %d, want >= 3", len(mock.requests))
	}
	assertRequestContainsOrderedSystemContext(t, mock.requests[2], "[Working State]", "[Memory Index]", "CONTINUATION INSTRUCTION")
}

func TestLoop_ReflectDetectsMidMessageContinueExecution(t *testing.T) {
	assertReflectMidMessageContinueLeavesNoSentinelInSession(t)
}

func TestLoop_ReflectDetectsInlineContinueExecution(t *testing.T) {
	assertReflectContinueLeavesNoSentinelInSession(t, "sess-inline-sentinel", "The observation window looks incomplete. CONTINUE_EXECUTION need one more evidence pass")
}

// (removed) TestLoop_Reflect{,Embedded}PromissoryExecutionContinuesInsteadOfFinalizing: these asserted
// that the reflect phase CONTINUED on promissory prose ("Next, I will…", "I will now proceed…") via the
// isPromissoryAssistantContent phrase-matcher. The design vote (D3) removed that guard: reflect now
// finalizes such content, and genuine continuation is driven by the model-emitted CONTINUE_EXECUTION
// sentinel (still tested above) plus the structured evidence gates. Answer fidelity is proven by the
// batched end-soak, not by string-matching future-tense prose.

func TestLoop_ReflectOpenCodeEvidenceIssueContinuesWithoutMagicPhrase(t *testing.T) {
	contextBuilder := NewContextBuilder(DefaultContextConfig())
	mock := &requestCapturingCompleter{
		responses: []*llm.Response{{
			Content: "The architecture documentation outlines several principles. The code implementation should be checked against those principles.",
		}},
	}
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything(),
		LLM:     mock,
		Context: contextBuilder,
	})

	session := NewSession("sess-open-code-evidence", "agent-1", "TestBot")
	session.AddUserMessage("review the architecture documentation and compare it directly with the code")
	docProof := agenttools.NewArtifactReadProof("workspace_file", "/Users/operator/code/roboticus/ARCHITECTURE.md", "# architecture")
	session.AddToolResultWithMetadata("call-doc", "read_file", "# architecture", docProof.Metadata(), false)
	session.AddSystemMessage("Your previous response was rejected by the task_deferral guard: architecture review finalized without code-side comparison evidence.")

	action, err := loop.reflect(context.Background(), session)
	if err != nil {
		t.Fatalf("reflect: %v", err)
	}
	if action != ActionThink {
		t.Fatalf("action = %v, want ActionThink continuation", action)
	}
	artifact := session.ContinuationArtifact()
	if artifact == nil {
		t.Fatal("expected continuation artifact for unresolved code-side evidence issue")
	}
	if !strings.Contains(artifact.RemainingWork, "code-side comparison evidence") {
		t.Fatalf("remaining work = %q, want code-side evidence issue", artifact.RemainingWork)
	}
	if got := session.LastAssistantContent(); strings.Contains(got, "architecture documentation outlines") {
		t.Fatalf("reflection final content was persisted despite unresolved evidence issue: %q", got)
	}
}

func TestLoop_ReflectNeverPersistsContinueExecutionSentinel(t *testing.T) {
	t.Run("mid_line_sentinel", func(t *testing.T) {
		assertReflectMidMessageContinueLeavesNoSentinelInSession(t)
	})
	t.Run("inline_sentinel", func(t *testing.T) {
		assertReflectContinueLeavesNoSentinelInSession(t, "sess-never-sentinel-inline", "I will continue. CONTINUE_EXECUTION parse the retrieved HTML")
	})
	t.Run("empty_reflect_with_tool_synth", func(t *testing.T) {
		contextBuilder := NewContextBuilder(DefaultContextConfig())
		contextBuilder.SetTools([]llm.ToolDef{{
			Type: "function",
			Function: llm.ToolFuncDef{
				Name:        "echo",
				Description: "echo test tool",
				Parameters:  json.RawMessage(`{"type":"object"}`),
			},
		}})
		mock := &mockCompleter{
			responses: []*llm.Response{
				{
					ToolCalls: []llm.ToolCall{{
						ID:   "call-1",
						Type: "function",
						Function: llm.ToolCallFunc{
							Name:      "echo",
							Arguments: `{"message":"test"}`,
						},
					}},
				},
				{Content: ""},
			},
		}
		reg := NewToolRegistry()
		reg.Register(&testTool{})
		loop := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything(),
			LLM:     mock,
			Tools:   reg,
			Context: contextBuilder,
		})
		session := NewSession("sess-never-sentinel-synth", "agent-1", "TestBot")
		session.AddUserMessage("run echo")
		if _, err := loop.Run(context.Background(), session); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		for _, msg := range session.Messages() {
			if strings.Contains(msg.Content, reflectContinuePrefix) {
				t.Fatalf("sentinel in session after synth path: %q (R-AGENT-198)", msg.Content)
			}
		}
	})
}
