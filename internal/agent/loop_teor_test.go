// Code organization: test file split by responsibility (~500-line cap).
package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/llm"
)

func TestLoop_ToolsStayLiveAfterObservation(t *testing.T) {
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
			{Content: "The tool returned hello."},
		},
	}
	reg := NewToolRegistry()
	reg.Register(&testTool{})
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything(),
		LLM:     mock,
		Tools:   reg,
		Context: contextBuilder,
	})

	session := NewSession("sess-teor-1", "agent-1", "TestBot")
	session.AddUserMessage("run the tool and tell me what happened")

	ctx := context.Background()
	ctx = core.WithModelOverride(ctx, "ollama/phi4-mini:latest")
	ctx = core.WithNoEscalate(ctx)
	ctx = core.WithModelCallTimeout(ctx, 42*time.Second)
	result, err := loop.Run(ctx, session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != "The tool returned hello." {
		t.Fatalf("result = %q, want final answer", result)
	}
	if len(mock.requests) != 2 {
		t.Fatalf("requests = %d, want 2", len(mock.requests))
	}
	if len(mock.requests[0].Tools) == 0 {
		t.Fatal("initial think request unexpectedly had no tools")
	}
	// The multi-step-chaining fix: after a tool observation the loop returns to THINK with tools LIVE
	// so the model can chain the next tool, instead of reflect (which nil'd tools) and cut multi-step
	// workflows off after one tool. The non-empty answer then finalizes directly in think.
	if len(mock.requests[1].Tools) == 0 {
		t.Fatalf("post-observation request tools = 0, want tools LIVE for chaining")
	}
	for i, req := range mock.requests {
		if req.Model != "ollama/phi4-mini:latest" {
			t.Fatalf("request[%d] model = %q, want benchmark override", i, req.Model)
		}
		if !req.NoEscalate {
			t.Fatalf("request[%d] NoEscalate = false, want true", i)
		}
		if req.ModelCallTimeout != 42*time.Second {
			t.Fatalf("request[%d] timeout = %s, want 42s", i, req.ModelCallTimeout)
		}
	}
	// Contract: the post-observation continuation request layers the continuation brief as a TRAILING
	// SYSTEM OVERLAY on top of full conversation history rather than replacing history with a synthetic
	// scaffold — the original user task must still be present. See R-AGENT-195 / R-AGENT-199.
	foundContinuationInstruction := false
	foundOriginalUserTask := false
	for _, msg := range mock.requests[1].Messages {
		if msg.Role == "system" && strings.Contains(msg.Content, "Post-observation continuation mode") {
			foundContinuationInstruction = true
		}
		if msg.Role == "user" && strings.Contains(msg.Content, "run the tool and tell me what happened") {
			foundOriginalUserTask = true
		}
	}
	if !foundContinuationInstruction {
		t.Fatal("post-observation request missing continuation contract system message")
	}
	if !foundOriginalUserTask {
		t.Fatal("post-observation request missing original user message — history was replaced instead of layered (regression)")
	}
}

func TestLoop_TEORReflectEmptyFinalizesFromObservedToolEvidence(t *testing.T) {
	contextBuilder := NewContextBuilder(DefaultContextConfig())
	contextBuilder.SetTools([]llm.ToolDef{{
		Type: "function",
		Function: llm.ToolFuncDef{
			Name:        "echo",
			Description: "echo test tool",
			Parameters:  json.RawMessage(`{"type":"object"}`),
		},
	}})

	// Post-fix flow: think(tool) -> act -> think(empty) -> reflect finalizer (empty) -> synthesize from
	// observed tool evidence. The post-tool think (tools live, for chaining) consumes one response, so an
	// empty answer is scripted for both the post-tool think and the reflect pass.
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
			{Content: ""},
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

	session := NewSession("sess-teor-empty-reflect", "agent-1", "TestBot")
	session.AddUserMessage("run the tool and summarize the result")

	result, err := loop.Run(context.Background(), session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.TrimSpace(result) != "hello" {
		t.Fatalf("result = %q, want observed tool evidence", result)
	}
	if session.LastAssistantContent() != "hello" {
		t.Fatalf("last assistant = %q, want observed tool evidence", session.LastAssistantContent())
	}
	if session.LastAssistantPhase() != "reflect" {
		t.Fatalf("last assistant phase = %q, want reflect", session.LastAssistantPhase())
	}
}

func TestLoop_TEORReflectAnswerWinsOverToolCallPreludeAndStatusOnlyWebEvidence(t *testing.T) {
	contextBuilder := NewContextBuilder(DefaultContextConfig())
	contextBuilder.SetTools([]llm.ToolDef{{
		Type: "function",
		Function: llm.ToolFuncDef{
			Name:        "http_fetch",
			Description: "fetch a URL",
			Parameters:  json.RawMessage(`{"type":"object","properties":{"url":{"type":"string"}}}`),
		},
	}})

	mock := &requestCapturingCompleter{
		responses: []*llm.Response{
			{
				Content: "Let me check what route that resolves to.",
				ToolCalls: []llm.ToolCall{{
					ID:   "call-1",
					Type: "function",
					Function: llm.ToolCallFunc{
						Name:      "http_fetch",
						Arguments: `{"url":"https://apis.google.com"}`,
					},
				}},
			},
			{Content: "I could not retrieve route-specific details from the link, so I cannot make a grounded recommendation about this ride yet."},
		},
	}
	reg := NewToolRegistry()
	reg.Register(&namedTestTool{name: "http_fetch"})
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything(),
		LLM:     mock,
		Tools:   reg,
		Context: contextBuilder,
	})

	session := NewSession("sess-teor-status-only-web", "agent-1", "TestBot")
	session.AddUserMessage("I'm thinking about taking this motorcycle trip today: https://maps.app.goo.gl/8jfsTisSnqoueth68. What do you think?")
	session.SetRequiredActionEvidence([]string{string(agenttools.OperationWebRead)})

	result, err := loop.Run(context.Background(), session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(result, "could not retrieve route-specific details") {
		t.Fatalf("result = %q, want reflected answer", result)
	}
	for _, forbidden := range []string{
		"Let me check what route that resolves to",
		"Observed web evidence",
		"HTTP 200 OK",
		"https://apis.google.com",
	} {
		if strings.Contains(result, forbidden) {
			t.Fatalf("result leaked %q instead of preserving reflected answer: %q", forbidden, result)
		}
	}
	// Post-fix: a non-empty grounded answer finalizes directly in the post-observation think turn
	// (tools were live for chaining; the model chose to answer), so the terminal phase is "think".
	if got := session.LastAssistantPhase(); got != "think" {
		t.Fatalf("last assistant phase = %q, want think", got)
	}
}

func TestLoop_TEORReflectMayExplicitlyReopenExecution(t *testing.T) {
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
			{Content: "CONTINUE_EXECUTION\nNeed one more execution step to finish the task."},
			{Content: "Done after explicit continuation."},
		},
	}
	reg := NewToolRegistry()
	reg.Register(&testTool{})
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything(),
		LLM:     mock,
		Tools:   reg,
		Context: contextBuilder,
	})

	session := NewSession("sess-teor-2", "agent-1", "TestBot")
	session.AddUserMessage("perform the task completely")

	ctx := context.Background()
	ctx = core.WithModelOverride(ctx, "deepseek/deepseek-v4-flash")
	ctx = core.WithNoEscalate(ctx)
	ctx = core.WithModelCallTimeout(ctx, 90*time.Second)
	result, err := loop.Run(ctx, session)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != "Done after explicit continuation." {
		t.Fatalf("result = %q, want continued final answer", result)
	}
	if len(mock.requests) != 3 {
		t.Fatalf("requests = %d, want 3", len(mock.requests))
	}
	// Post-fix: after the tool observation the loop returns to THINK with tools live (requests[1]); the
	// model emits CONTINUE_EXECUTION there, and the post-continuation think (requests[2]) also has tools.
	if len(mock.requests[1].Tools) == 0 {
		t.Fatalf("post-observation request tools = 0, want tools LIVE for chaining")
	}
	if len(mock.requests[2].Tools) == 0 {
		t.Fatal("post-continuation think request unexpectedly had no tools")
	}
	for i, req := range mock.requests {
		if req.Model != "deepseek/deepseek-v4-flash" {
			t.Fatalf("request[%d] model = %q, want benchmark override", i, req.Model)
		}
		if !req.NoEscalate {
			t.Fatalf("request[%d] NoEscalate = false, want true", i)
		}
		if req.ModelCallTimeout != 90*time.Second {
			t.Fatalf("request[%d] timeout = %s, want 90s", i, req.ModelCallTimeout)
		}
	}
	// Contract: continuation think request layers the continuation
	// brief as a TRAILING SYSTEM OVERLAY on top of full conversation
	// history (including prior assistant tool_calls and tool results).
	// See R-AGENT-196 / R-AGENT-199.
	foundContinuationInstruction := false
	foundRemainingWork := false
	foundOriginalUserTask := false
	for _, msg := range mock.requests[2].Messages {
		if msg.Role == "system" && strings.Contains(msg.Content, "Post-observation continuation mode") {
			foundContinuationInstruction = true
		}
		if msg.Role == "system" && strings.Contains(msg.Content, "REMAINING WORK") {
			foundRemainingWork = true
		}
		if msg.Role == "user" && strings.Contains(msg.Content, "perform the task completely") {
			foundOriginalUserTask = true
		}
	}
	if !foundContinuationInstruction {
		t.Fatal("post-reflection continuation request missing continuation contract system message")
	}
	if !foundRemainingWork {
		t.Fatal("post-reflection continuation request missing canonical continuation payload (must be a trailing system overlay)")
	}
	if !foundOriginalUserTask {
		t.Fatal("post-reflection continuation request missing original user message — history was replaced instead of layered (regression)")
	}
	if got := session.LastAssistantContent(); got != "Done after explicit continuation." {
		t.Fatalf("last assistant content = %q, want continued final answer", got)
	}
	// CONTINUE_EXECUTION sentinel must NEVER be persisted to session history.
	// With prefix-only detection, a model that emitted prose before the
	// sentinel would leak the entire response (sentinel and all) into chat.
	for _, msg := range session.Messages() {
		if strings.Contains(msg.Content, reflectContinuePrefix) {
			t.Fatalf("session message contained literal %q sentinel: %q (regression — sentinel must be consumed by framework, never persisted)", reflectContinuePrefix, msg.Content)
		}
	}
}
