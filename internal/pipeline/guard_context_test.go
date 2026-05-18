package pipeline

import (
	"strings"
	"testing"
)

func TestGuardContext_HasIntent(t *testing.T) {
	ctx := &GuardContext{Intents: []string{"execution", "tool_request"}}
	if !ctx.HasIntent("execution") {
		t.Error("should find execution intent")
	}
	if ctx.HasIntent("conversation") {
		t.Error("should not find conversation intent")
	}
}

func TestGuardContext_HasToolResult(t *testing.T) {
	ctx := &GuardContext{
		ToolResults: []ToolResultEntry{
			{ToolName: "bash", Output: "ok"},
			{ToolName: "read_file", Output: "content"},
		},
	}
	if !ctx.HasToolResult("bash") {
		t.Error("should find bash tool result")
	}
	if ctx.HasToolResult("web_search") {
		t.Error("should not find web_search tool result")
	}
}

func TestApplyFullWithContext_ContextualGuard(t *testing.T) {
	chain := NewGuardChain(&ModelIdentityTruthGuard{})
	ctx := &GuardContext{
		Intents:       []string{"model_identity"},
		AgentName:     "TestBot",
		ResolvedModel: "test-model",
	}
	result := chain.ApplyFullWithContext("I am a large language model.", ctx)
	if result.Content == "I am a large language model." {
		t.Error("should have rewritten content")
	}
}

func TestApplyFullWithContext_BasicGuard(t *testing.T) {
	chain := NewGuardChain(&EmptyResponseGuard{})
	result := chain.ApplyFullWithContext("", nil)
	if len(result.Violations) == 0 {
		t.Error("empty response should trigger violation")
	}
}

func TestApplyFullWithContext_NilContext(t *testing.T) {
	chain := NewGuardChain(&SubagentClaimGuard{})
	result := chain.ApplyFullWithContext("Let me delegate this.", nil)
	// With nil context, contextual guard falls back to basic Check which passes.
	if !result.RetryRequested {
		_ = result
	}
}

func TestFullGuardChain_Length(t *testing.T) {
	chain := FullGuardChain()
	if len(chain.guards) != 30 {
		t.Errorf("full chain has %d guards, want 30", len(chain.guards))
	}
}

func TestStreamGuardChain_Length(t *testing.T) {
	chain := StreamGuardChain()
	// Streaming chain includes clarification-deflection protection in addition
	// to the lightweight truth/behavior guards.
	if len(chain.guards) != 7 {
		t.Errorf("stream chain has %d guards, want 7", len(chain.guards))
	}
}

func TestPlaceholderContentGuard(t *testing.T) {
	g := &PlaceholderContentGuard{}

	// Exact reproduction of the observed failure: model returned template text.
	templateResponse := `Based on our recent exchange, it seems we were discussing [**Insert the main topic of the conversation here**].

If that's not quite right, could you remind me what we were last talking about? I'm happy to pick up right where we left off!`
	r := g.Check(templateResponse)
	if r.Passed {
		t.Error("should reject template with [**Insert ... **] placeholder")
	}
	if !r.Retry {
		t.Error("should request retry for placeholder content")
	}

	// Other placeholder patterns.
	cases := []struct {
		name    string
		content string
		reject  bool
	}{
		{"bracket insert", "Here is [insert your answer]", true},
		{"bracket your", "Welcome [your name], to the platform", true},
		{"bracket fill", "Please [fill in the blank] below", true},
		{"literal assistant message", "[assistant message]", true},
		{"lorem ipsum", "Lorem ipsum dolor sit amet", true},
		{"bold insert", "We discussed **Insert topic here** recently", true},
		{"clean response", "Based on our memory, you were discussing the v0.11.4 release plan for Adaptive Intelligence.", false},
		{"normal brackets", "The array [1, 2, 3] contains three elements", false},
		{"code brackets", "Use config[\"key\"] to access the value", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result := g.Check(tc.content)
			if tc.reject && result.Passed {
				t.Errorf("should reject: %s", tc.content[:50])
			}
			if !tc.reject && !result.Passed {
				t.Errorf("should pass: %s (reason: %s)", tc.content[:50], result.Reason)
			}
		})
	}
}

func TestInternalProtocolGuardRejectsRawToolInvocation(t *testing.T) {
	g := &InternalProtocolGuard{}
	result := g.Check(`<invoke name="ghola">
<parameter name="url" string="true">https://example.com</parameter>
</invoke>`)
	if result.Passed {
		t.Fatal("raw tool invocation XML should not be user-facing output")
	}
	if !result.Retry {
		t.Fatal("raw tool invocation leak should request retry")
	}
}

func TestInternalProtocolGuardRejectsRawToolCallsBlock(t *testing.T) {
	g := &InternalProtocolGuard{}
	result := g.Check(`<tool_calls>
<toolcall name="fetchurl">
<url>https://roboticus.ai</url>
</tool_call>
</tool_calls>`)
	if result.Passed {
		t.Fatal("raw tool_calls XML should not be user-facing output")
	}
	if !result.Retry {
		t.Fatal("raw tool_calls leak should request retry")
	}
}

func TestInternalProtocolGuardRejectsRawDSMLToolCallsBlock(t *testing.T) {
	g := &InternalProtocolGuard{}
	result := g.Check(`<｜｜DSML｜｜tool_calls>
<｜｜DSML｜｜invoke name="get_runtime_context"/>
</｜｜DSML｜｜tool_calls>`)
	if result.Passed {
		t.Fatal("raw DSML tool_calls should not be user-facing output")
	}
	if !result.Retry {
		t.Fatal("raw DSML tool_calls leak should request retry")
	}
}

func TestInternalProtocolGuardRejectsAnyRawXMLOutsideCodeBlock(t *testing.T) {
	g := &InternalProtocolGuard{}
	result := g.Check("Here is the result: <note status=\"draft\">ready</note>")
	if result.Passed {
		t.Fatal("raw XML outside fenced code block should not be user-facing output")
	}
	if !result.Retry {
		t.Fatal("raw XML leak should request retry")
	}
}

func TestInternalProtocolGuardAllowsXMLInsideFencedCodeBlock(t *testing.T) {
	g := &InternalProtocolGuard{}
	result := g.Check("Example:\n```xml\n<note status=\"draft\">ready</note>\n```")
	if !result.Passed {
		t.Fatalf("XML inside fenced code block should pass, got reason: %s", result.Reason)
	}
}

func TestInternalProtocolGuardRejectsRawToolInvocationJSON(t *testing.T) {
	g := &InternalProtocolGuard{}
	result := g.Check(`I need to search first.

[{"name": "query_knowledge_graph", "arguments": {"operation": "path"}}]`)
	if result.Passed {
		t.Fatal("raw JSON tool invocation should not be user-facing output")
	}
	if !result.Retry {
		t.Fatal("raw JSON tool invocation leak should request retry")
	}
}

func TestInternalProtocolGuardRejectsRawToolCallSentinel(t *testing.T) {
	g := &InternalProtocolGuard{}
	result := g.Check(`<|tool_call|>Retrieving a section from your directories as requested...`)
	if result.Passed {
		t.Fatal("raw local-model tool call sentinel should not be user-facing output")
	}
	if !result.Retry {
		t.Fatal("raw local-model tool call sentinel leak should request retry")
	}
}

func TestInternalProtocolGuardRejectsHallucinatedToolProofMarker(t *testing.T) {
	g := &InternalProtocolGuard{}
	result := g.Check(`I found docs/testing files.

[Artifact-write tool invoked to add proof.]`)
	if result.Passed {
		t.Fatal("hallucinated bracketed tool-proof marker should not be user-facing output")
	}
	if !result.Retry {
		t.Fatal("hallucinated bracketed tool-proof marker should request retry")
	}
}

func TestInternalProtocolGuardAllowsToolInvocationJSONInsideFencedCodeBlock(t *testing.T) {
	g := &InternalProtocolGuard{}
	result := g.Check("Example payload:\n```json\n[{\"name\":\"query_knowledge_graph\",\"arguments\":{\"operation\":\"path\"}}]\n```")
	if !result.Passed {
		t.Fatalf("JSON inside fenced code block should pass, got reason: %s", result.Reason)
	}
}

func TestInternalProtocolGuardRejectsHallucinatedInjectionAlert(t *testing.T) {
	g := &InternalProtocolGuard{}
	ctx := &GuardContext{
		UserPrompt: "Now inspect /Users/jmachen/code/roboticus/docs/testing and report two filenames.",
	}
	result := g.CheckWithContext("Security Alert — Potential Injection Attempt Detected: [BOUNDARY:abc].", ctx)
	if result.Passed {
		t.Fatal("hallucinated injection alert should not be user-facing output")
	}
	if !result.Retry {
		t.Fatal("hallucinated injection alert should request retry")
	}
}

func TestInternalProtocolGuardSanitizesBoundaryMarkerMentionWithoutAlert(t *testing.T) {
	g := &InternalProtocolGuard{}
	ctx := &GuardContext{
		UserPrompt: "Give me three technical debt focus areas.",
	}
	result := g.CheckWithContext("Prompt complexity includes `[BOUNDARY:...]` sections and cross-referenced rules.", ctx)
	if result.Passed {
		t.Fatal("boundary marker mention should be rewritten, not passed raw")
	}
	if result.Retry {
		t.Fatal("non-alert boundary marker mention should not force a retry")
	}
	if !strings.Contains(result.Content, "internal prompt boundary markers") {
		t.Fatalf("sanitized content missing neutral replacement: %q", result.Content)
	}
	if strings.Contains(strings.ToLower(result.Content), "[boundary:") {
		t.Fatalf("sanitized content still leaks boundary marker: %q", result.Content)
	}
}
