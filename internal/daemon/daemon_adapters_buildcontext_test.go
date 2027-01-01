// Code organization: test file split by responsibility (~500-line cap).
package daemon

import (
	"context"
	"roboticus/internal/agent"
	"roboticus/internal/agent/tools"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline/turnpolicy"
	"roboticus/internal/session"
	"strings"
	"testing"
	"time"
)

// systemText joins every system-role message's content. Per-turn grounding (proof
// obligations, capability snapshot, selected-tool count, Local time) now lands in a SEPARATE
// dynamic_grounding system message after the tool catalog — not concatenated into msg[0] —
// so the static prefix (msg[0]) stays byte-stable for prefix caching. Assertions about what
// the model RECEIVES in its system context must look across all system messages, not just
// msg[0]; a negative check over systemText is stronger (content absent everywhere, not just msg[0]).
func systemText(req *llm.Request) string {
	var b strings.Builder
	for _, m := range req.Messages {
		if m.Role == "system" {
			b.WriteString(m.Content)
			b.WriteString("\n")
		}
	}
	return b.String()
}

// ---------------------------------------------------------------------------
// buildAgentContext
// ---------------------------------------------------------------------------

func TestBuildAgentContext_Basic(t *testing.T) {
	sess := session.New("s1", "a1", "TestBot")
	sess.AddUserMessage("Hello there")

	// No tools, no retriever — should not panic.
	ctx := buildAgentContext(context.Background(), sess, nil, nil, nil, tools.DefaultToolSearchConfig(), agent.PromptConfig{
		AgentName: "TestBot",
	}, nil, nil, false)
	if ctx == nil {
		t.Fatal("context builder should not be nil")
	}
}

func TestBuildAgentContext_WithTools(t *testing.T) {
	sess := session.New("s1", "a1", "TestBot")
	sess.AddUserMessage("test")

	reg := agent.NewToolRegistry()
	reg.Register(&tools.EchoTool{})

	ctx := buildAgentContext(context.Background(), sess, nil, reg, nil, tools.DefaultToolSearchConfig(), agent.PromptConfig{
		AgentName: "TestBot",
	}, nil, nil, false)
	if ctx == nil {
		t.Fatal("context builder should not be nil")
	}
}

func TestBuildAgentContext_PromptToolRosterUsesSelectedDefs(t *testing.T) {
	sess := session.New("s1", "a1", "TestBot")
	sess.AddUserMessage("test")
	sess.SetSelectedToolDefs([]llm.ToolDef{
		{
			Type: "function",
			Function: llm.ToolFuncDef{
				Name:        "echo",
				Description: "Echo a string back",
			},
		},
	})

	ctx := buildAgentContext(context.Background(), sess, nil, nil, nil, tools.DefaultToolSearchConfig(), agent.PromptConfig{
		AgentName: "TestBot",
		ToolNames: []string{"echo", "search_memories"},
		ToolDescs: [][2]string{
			{"echo", "Echo a string back"},
			{"search_memories", "Search long-term memory"},
		},
	}, nil, nil, false)
	req := ctx.BuildRequest(sess)
	if len(req.Messages) == 0 || req.Messages[0].Role != "system" {
		t.Fatalf("expected system prompt in first message")
	}
	prompt := systemText(req)
	// The compact count moved to the dynamic-tail "## Selected Tools" block to
	// keep the tool-use prose byte-stable for the KV-cache prefix.
	if !strings.Contains(prompt, "1 selected runtime tool(s) as structured definitions") {
		t.Fatal("expected compact selected-tool hint in prompt")
	}
	if strings.Contains(prompt, "Echo a string back") || strings.Contains(prompt, "Search long-term memory") {
		t.Fatal("prompt should not restate selected or out-of-surface tool descriptions")
	}
	if len(req.Tools) != 1 || req.Tools[0].Function.Name != "echo" {
		t.Fatalf("structured tool surface drifted from selected defs: %+v", req.Tools)
	}
}

func TestBuildAgentContext_AddsWebProofObligationsForRequiredWebRead(t *testing.T) {
	sess := session.New("s1", "a1", "TestBot")
	sess.AddUserMessage("Use current external evidence to check the weather in Springfield.")
	sess.SetRequiredActionEvidence([]string{string(tools.OperationWebRead)})
	sess.SetSelectedToolDefs([]llm.ToolDef{
		{
			Type: "function",
			Function: llm.ToolFuncDef{
				Name:        "http_fetch",
				Description: "Fetch a URL",
			},
		},
	})

	ctx := buildAgentContext(context.Background(), sess, nil, nil, nil, tools.DefaultToolSearchConfig(), agent.PromptConfig{
		AgentName: "TestBot",
	}, nil, nil, false)
	req := ctx.BuildRequest(sess)
	if len(req.Messages) == 0 || req.Messages[0].Role != "system" {
		t.Fatalf("expected system prompt in first message")
	}
	prompt := systemText(req)
	if !strings.Contains(prompt, "## Turn Proof Obligations") {
		t.Fatal("expected proof-obligation block for selected web-read tool")
	}
	if !strings.Contains(prompt, "successful web-read observation") {
		t.Fatal("expected live web-read proof obligation")
	}
	if !strings.Contains(prompt, "Do not claim browser or live-data capability is unavailable") {
		t.Fatal("expected proactive capability-denial prevention")
	}
	if !strings.Contains(prompt, "Next assistant action must call one selected web-read tool") {
		t.Fatal("expected direct web-read execution guidance")
	}
	if !strings.Contains(prompt, "http_fetch") {
		t.Fatal("expected selected web-read tool name in proof guidance")
	}
}

func TestBuildAgentContext_DoesNotAddWebProofObligationsForAvailableWebToolOnly(t *testing.T) {
	sess := session.New("s1", "a1", "TestBot")
	sess.AddUserMessage("Review your memories and identify a proactive action.")
	sess.SetSelectedToolDefs([]llm.ToolDef{
		{
			Type: "function",
			Function: llm.ToolFuncDef{
				Name:        "http_fetch",
				Description: "Fetch a URL",
			},
		},
	})

	ctx := buildAgentContext(context.Background(), sess, nil, nil, nil, tools.DefaultToolSearchConfig(), agent.PromptConfig{
		AgentName: "TestBot",
	}, nil, nil, false)
	req := ctx.BuildRequest(sess)
	prompt := systemText(req)
	if strings.Contains(prompt, "Live/current external-information turns") {
		t.Fatal("available web-read tools alone must not create live-web proof obligations")
	}
}

func TestBuildAgentContext_AddsMemoryActionProofObligations(t *testing.T) {
	sess := session.New("s1", "a1", "TestBot")
	sess.AddUserMessage("Review your memories and see if there is some proactive action you can take without requiring substantial input from me.")
	sess.SetTurnEnvelopePolicy("standard", string(turnpolicy.ToolProfileFocusedMemoryAction), "memory-backed proactive action should use focused memory and runtime evidence")
	sess.SetRequiredActionEvidence([]string{string(tools.OperationMemoryRead)})
	sess.SetSelectedToolDefs([]llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "recall_memory", Description: "Recall memories"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "get_runtime_context", Description: "Read runtime context"}},
	})

	ctx := buildAgentContext(context.Background(), sess, nil, nil, nil, tools.DefaultToolSearchConfig(), agent.PromptConfig{
		AgentName: "TestBot",
	}, nil, nil, false)
	req := ctx.BuildRequest(sess)
	prompt := systemText(req)
	if !strings.Contains(prompt, "Memory-backed proactive-action turns") {
		t.Fatal("expected proactive memory proof obligation")
	}
	if !strings.Contains(prompt, "Next assistant action must call one selected memory, runtime, or task-inspection tool") {
		t.Fatal("expected direct memory/runtime inspection guidance")
	}
	if !strings.Contains(prompt, "recall_memory") || !strings.Contains(prompt, "get_runtime_context") {
		t.Fatalf("expected selected inspection tools in proof guidance: %s", prompt)
	}
}

func TestBuildAgentContext_AddsLiteralPhraseProofObligations(t *testing.T) {
	sess := session.New("s1", "a1", "TestBot")
	sess.AddUserMessage("Reply in one short sentence that includes the phrase web stream lifecycle ok.")

	ctx := buildAgentContext(context.Background(), sess, nil, nil, nil, tools.DefaultToolSearchConfig(), agent.PromptConfig{
		AgentName: "TestBot",
	}, nil, nil, false)
	req := ctx.BuildRequest(sess)
	if len(req.Messages) == 0 || req.Messages[0].Role != "system" {
		t.Fatalf("expected system prompt in first message")
	}
	prompt := systemText(req)
	if !strings.Contains(prompt, "Literal output-contract turns") {
		t.Fatal("expected literal output-contract proof obligation")
	}
	if !strings.Contains(prompt, "output that sentence directly") {
		t.Fatal("expected proactive literal phrase instruction")
	}
	if !strings.Contains(prompt, "do not ask for more context") {
		t.Fatal("expected context-deferral prevention")
	}
}

func TestBuildAgentContext_PromptToolRosterClearsWhenSelectedDefsEmpty(t *testing.T) {
	sess := session.New("s1", "a1", "TestBot")
	sess.AddUserMessage("test")
	sess.SetSelectedToolDefs([]llm.ToolDef{})

	ctx := buildAgentContext(context.Background(), sess, nil, nil, nil, tools.DefaultToolSearchConfig(), agent.PromptConfig{
		AgentName: "TestBot",
		ToolNames: []string{"echo", "search_memories"},
		ToolDescs: [][2]string{
			{"echo", "Echo a string back"},
			{"search_memories", "Search long-term memory"},
		},
	}, nil, nil, false)
	req := ctx.BuildRequest(sess)
	if len(req.Messages) == 0 || req.Messages[0].Role != "system" {
		t.Fatalf("expected system prompt in first message")
	}
	prompt := systemText(req)
	if strings.Contains(prompt, "Echo a string back") || strings.Contains(prompt, "Search long-term memory") {
		t.Fatal("prompt should not advertise verbose tool descriptions when the pipeline selected zero tools")
	}
	if len(req.Tools) != 0 {
		t.Fatalf("structured tool surface should be empty, got %+v", req.Tools)
	}
}

func TestBuildAgentContext_PropagatesTurnWeight(t *testing.T) {
	sess := session.New("s1", "a1", "TestBot")
	sess.AddUserMessage("hello")
	sess.SetTaskVerificationHints("code", "complex", "execute_directly", nil)
	sess.SetTurnEnvelopePolicy("light", "", "simple conversational turn should stay minimal")

	ctx := buildAgentContext(context.Background(), sess, nil, nil, nil, tools.DefaultToolSearchConfig(), agent.PromptConfig{
		AgentName: "TestBot",
	}, nil, nil, false)
	req := ctx.BuildRequest(sess)
	if req.TurnWeight != "light" {
		t.Fatalf("TurnWeight = %q, want light", req.TurnWeight)
	}
	if req.TaskIntent != "code" {
		t.Fatalf("TaskIntent = %q, want code", req.TaskIntent)
	}
	if req.TaskComplexity != "complex" {
		t.Fatalf("TaskComplexity = %q, want complex", req.TaskComplexity)
	}
	if req.IntentClass != llm.IntentCoding.String() {
		t.Fatalf("IntentClass = %q, want %q", req.IntentClass, llm.IntentCoding.String())
	}
}

func TestEffectiveLoopDuration_RaisesAnalysisAuthoringFloor(t *testing.T) {
	sess := session.New("s1", "a1", "TestBot")
	sess.SetTurnEnvelopePolicy(
		string(turnpolicy.TurnWeightStandard),
		string(turnpolicy.ToolProfileFocusedAnalysisAuthoring),
		"web-sourced artifact authoring should retain both source-read and artifact-write tools",
	)

	got := effectiveLoopDuration(90*time.Second, sess, 300*time.Second, 0)
	if got != 300*time.Second {
		t.Fatalf("effective loop duration = %s, want 300s", got)
	}
}

func TestEffectiveLoopDuration_RaisesFocusedAuthoringFloor(t *testing.T) {
	sess := session.New("s1", "a1", "TestBot")
	sess.SetTurnEnvelopePolicy(
		string(turnpolicy.TurnWeightStandard),
		string(turnpolicy.ToolProfileFocusedAuthoring),
		"artifact authoring should retain write-proof tools",
	)

	got := effectiveLoopDuration(90*time.Second, sess, 300*time.Second, 0)
	if got != 300*time.Second {
		t.Fatalf("effective loop duration = %s, want 300s", got)
	}
}

func TestEffectiveLoopDuration_PreservesHigherConfiguredBudget(t *testing.T) {
	sess := session.New("s1", "a1", "TestBot")
	sess.SetTurnEnvelopePolicy(
		string(turnpolicy.TurnWeightStandard),
		string(turnpolicy.ToolProfileFocusedAnalysisAuthoring),
		"web-sourced artifact authoring should retain both source-read and artifact-write tools",
	)

	got := effectiveLoopDuration(10*time.Minute, sess, 300*time.Second, 0)
	if got != 10*time.Minute {
		t.Fatalf("effective loop duration = %s, want 10m", got)
	}
}

func TestEffectiveLoopDuration_FloorsBySlowModelTurnBudget(t *testing.T) {
	// A slow local model (300s per call) must get a loop deadline large enough
	// for a multi-step turn (3x = 900s), not the model-blind 90s global budget
	// that kills it mid-call. A plain session carries no profile floor.
	sess := session.New("s1", "a1", "TestBot")

	got := effectiveLoopDuration(90*time.Second, sess, 300*time.Second, 300*time.Second)
	if got != 900*time.Second {
		t.Fatalf("effective loop duration = %s, want 900s (model turn budget floor)", got)
	}
}

func TestEffectiveLoopDuration_NoModelFloorWhenTimeoutUnknown(t *testing.T) {
	// modelCallTimeout=0 (provider unknown) must leave the configured budget
	// untouched.
	sess := session.New("s1", "a1", "TestBot")

	got := effectiveLoopDuration(90*time.Second, sess, 300*time.Second, 0)
	if got != 90*time.Second {
		t.Fatalf("effective loop duration = %s, want 90s (no model floor)", got)
	}
}

func TestBuildAgentContext_ReusesSelectedToolSurfaceAcrossLoopTurns(t *testing.T) {
	sess := session.New("s1", "a1", "TestBot")
	sess.AddUserMessage("use a tool if needed")
	sess.SetSelectedToolDefs([]llm.ToolDef{
		{
			Type: "function",
			Function: llm.ToolFuncDef{
				Name:        "echo",
				Description: "Echo a string back",
			},
		},
	})

	reg := agent.NewToolRegistry()
	reg.Register(&tools.EchoTool{})
	reg.Register(&tools.WebSearchTool{})

	ctx := buildAgentContext(context.Background(), sess, nil, reg, nil, tools.DefaultToolSearchConfig(), agent.PromptConfig{
		AgentName: "TestBot",
		ToolNames: []string{"echo", "web_search"},
		ToolDescs: [][2]string{
			{"echo", "Echo a string back"},
			{"web_search", "Search the web"},
		},
	}, nil, nil, false)

	req1 := ctx.BuildRequest(sess)
	if len(req1.Tools) != 1 || req1.Tools[0].Function.Name != "echo" {
		t.Fatalf("first request tool surface = %+v, want only echo", req1.Tools)
	}

	sess.AddAssistantMessage("I will use echo.", []llm.ToolCall{{
		ID:   "call-1",
		Type: "function",
		Function: llm.ToolCallFunc{
			Name:      "echo",
			Arguments: `{"text":"hello"}`,
		},
	}})
	sess.AddToolResult("call-1", "echo", "hello", false)
	sess.AddUserMessage("continue")

	req2 := ctx.BuildRequest(sess)
	if len(req2.Tools) != 1 || req2.Tools[0].Function.Name != "echo" {
		t.Fatalf("loop-turn request tool surface = %+v, want only echo", req2.Tools)
	}
	if strings.Contains(systemText(req2), "Search the web") {
		t.Fatal("prompt drifted back to verbose registry tool descriptions on later loop turn")
	}
	if !strings.Contains(systemText(req2), "1 selected runtime tool(s) as structured definitions") {
		t.Fatal("prompt lost compact selected-tool hint on later loop turn")
	}
}
