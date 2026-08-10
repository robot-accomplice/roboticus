// Code organization: test file split by responsibility (~500-line cap).
package agent

import (
	"context"
	"strings"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
)

func TestShouldBlockRedundantSourceReadForArtifactWrite(t *testing.T) {
	sess := NewSession("sess-source-phase", "agent-1", "TestBot")
	sess.SetExpectedSourceURLs([]string{"https://example.com"})
	sess.SetExpectedArtifactPaths([]string{"tmp/web-source-artifact-soak.md"})
	sess.SetSelectedToolDefs([]llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "http_fetch"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "write_file"}},
	})
	sess.AddToolResult("source-1", "http_fetch", "HTTP 200 OK\n<html>Example Domain</html>", false)

	if !shouldBlockRedundantSourceReadForArtifactWrite(sess, "http_fetch") {
		t.Fatal("expected duplicate source-read to be blocked after source evidence before artifact write")
	}
	if got := selectedArtifactWriteToolNamesForTurnSurface(sess); got != "write_file" {
		t.Fatalf("selected artifact write tools = %q, want write_file", got)
	}
}

func TestSynthesizeFromToolResultsSkipsStatusOnlyWebEvidence(t *testing.T) {
	sess := NewSession("sess-status-only-web", "agent-1", "TestBot")
	sess.AddToolResult("source-1", "http_fetch", "Observed web evidence from https://apis.google.com: HTTP/1.1 200 OK.", false)

	if got := (&Loop{}).synthesizeFromToolResults(sess); got != "" {
		t.Fatalf("status-only web observation must not become fallback user content: %q", got)
	}
}

func TestShouldBlockArtifactWriteBeforeSourceRead(t *testing.T) {
	sess := NewSession("sess-source-before-write", "agent-1", "TestBot")
	sess.SetExpectedSourceURLs([]string{"https://example.com"})
	sess.SetExpectedArtifactPaths([]string{"tmp/web-source-artifact-soak.md"})
	sess.SetSelectedToolDefs([]llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "http_fetch"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "write_file"}},
	})

	if !shouldBlockArtifactWriteBeforeSourceRead(sess, "write_file") {
		t.Fatal("expected artifact write to be blocked until source-read proof exists")
	}
	if got := selectedWebReadToolNamesForTurnSurface(sess); got != "http_fetch" {
		t.Fatalf("selected web-read tools = %q, want http_fetch", got)
	}
}

func TestShouldBlockRedundantSourceReadForArtifactWrite_AllowsAfterWriteProof(t *testing.T) {
	sess := NewSession("sess-source-phase-done", "agent-1", "TestBot")
	sess.SetExpectedSourceURLs([]string{"https://example.com"})
	sess.SetExpectedArtifactPaths([]string{"tmp/web-source-artifact-soak.md"})
	sess.AddToolResult("source-1", "http_fetch", "HTTP 200 OK\n<html>Example Domain</html>", false)
	sess.AddToolResult("write-1", "write_file", `{"proof_type":"artifact_write","path":"tmp/web-source-artifact-soak.md"}`, false)

	if shouldBlockRedundantSourceReadForArtifactWrite(sess, "http_fetch") {
		t.Fatal("duplicate source-read should not be blocked after artifact-write proof exists")
	}
}

func TestConstrainRequestToolsForArtifactWritePhase(t *testing.T) {
	sess := NewSession("sess-source-phase-tools", "agent-1", "TestBot")
	sess.SetExpectedSourceURLs([]string{"https://example.com"})
	sess.SetExpectedArtifactPaths([]string{"tmp/web-source-artifact-soak.md"})
	sess.SetRequiredActionEvidence([]string{string(agenttools.OperationArtifactWrite)})
	sess.AddToolResult("source-1", "http_fetch", "HTTP 200 OK\n<html>Example Domain</html>", false)
	req := &llm.Request{Tools: []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "http_fetch"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "search_files"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "write_file"}},
	}}

	instruction, constrained := constrainRequestToolsForArtifactWritePhase(sess, req)
	if !constrained {
		t.Fatal("expected artifact-write phase to narrow request tools")
	}
	if !strings.Contains(instruction, "Source-read evidence has already been collected") {
		t.Fatalf("instruction = %q, want source-read phase message", instruction)
	}
	if len(req.Tools) != 1 || req.Tools[0].Function.Name != "write_file" {
		t.Fatalf("tools = %#v, want only write_file", req.Tools)
	}
}

func TestConstrainRequestToolsForDirectArtifactWriteTurn(t *testing.T) {
	sess := NewSession("sess-direct-artifact-tools", "agent-1", "TestBot")
	sess.SetExpectedArtifactPaths([]string{"tmp/acme-interview-prep-soak.md"})
	sess.SetRequiredActionEvidence([]string{string(agenttools.OperationArtifactWrite)})
	req := &llm.Request{Tools: []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "search_files"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "write_file"}},
	}}

	instruction, constrained := constrainRequestToolsForArtifactWritePhase(sess, req)
	if !constrained {
		t.Fatal("expected direct artifact write turn to narrow request tools")
	}
	if !strings.Contains(instruction, "known destination path") {
		t.Fatalf("instruction = %q, want known destination path message", instruction)
	}
	if len(req.Tools) != 1 || req.Tools[0].Function.Name != "write_file" {
		t.Fatalf("tools = %#v, want only write_file", req.Tools)
	}
}

// Pre-response delegation shaping: composing a subagent without then orchestrating it (the
// narrated-delegation signature) must trigger the phase — pinning orchestrate-subagents and
// steering toward a real call — and must stop once an orchestrate-subagents call has run.
func TestConstrainRequestToolsForDelegationPhase(t *testing.T) {
	sess := NewSession("sess-deleg-phase", "agent-1", "TestBot")
	sess.AddToolResult("c1", "compose-subagent", `{"created":true,"subagent":{"name":"geopolitical_analyst"}}`, false)
	req := &llm.Request{Tools: []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "get_subagent_status"}},
	}}

	instruction, constrained := constrainRequestToolsForDelegationPhase(sess, req, nil)
	if !constrained {
		t.Fatal("expected delegation phase to fire after compose-without-orchestrate")
	}
	if !strings.Contains(instruction, "orchestrate-subagents tool call") {
		t.Fatalf("instruction = %q, want orchestrate-subagents steer", instruction)
	}

	// Once orchestrate-subagents has actually run, the action is satisfied — no steer.
	sess.AddToolResult("c2", "orchestrate-subagents", `{"started":true}`, false)
	if _, constrained := constrainRequestToolsForDelegationPhase(sess, req, nil); constrained {
		t.Fatal("delegation phase must not fire once orchestrate-subagents has succeeded")
	}
}

func TestLoop_ReflectMissingArtifactWriteProofContinuesInsteadOfFinalizing(t *testing.T) {
	contextBuilder := NewContextBuilder(DefaultContextConfig())
	mock := &requestCapturingCompleter{
		responses: []*llm.Response{{
			Content: "The dossier has been successfully created and written to your Obsidian vault.",
		}},
	}
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything(),
		LLM:     mock,
		Context: contextBuilder,
	})

	session := NewSession("sess-missing-artifact-proof", "agent-1", "TestBot")
	session.AddUserMessage("Using only publicly available information, produce a detailed dossier of me and write it to my Obsidian vault")
	session.SetRequiredActionEvidence([]string{string(agenttools.OperationArtifactWrite)})
	session.AddToolResult("call-search", "browser_navigate", "Metacritic page loaded", false)

	action, err := loop.reflect(context.Background(), session)
	if err != nil {
		t.Fatalf("reflect: %v", err)
	}
	if action != ActionThink {
		t.Fatalf("action = %v, want ActionThink continuation", action)
	}
	artifact := session.ContinuationArtifact()
	if artifact == nil {
		t.Fatal("expected continuation artifact for missing artifact-write proof")
	}
	if !strings.Contains(artifact.RemainingWork, "artifact-write proof") {
		t.Fatalf("remaining work = %q, want artifact-write proof issue", artifact.RemainingWork)
	}
	if got := session.LastAssistantContent(); strings.Contains(got, "successfully created") {
		t.Fatalf("reflection false success was persisted despite missing proof: %q", got)
	}
}

func TestLoop_ThinkMissingArtifactWriteProofContinuesInsteadOfFinalizing(t *testing.T) {
	contextBuilder := NewContextBuilder(DefaultContextConfig())
	mock := &requestCapturingCompleter{
		responses: []*llm.Response{{
			Content: "I drafted the Acme interview prep note and saved it in your vault.",
		}},
	}
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything(),
		LLM:     mock,
		Context: contextBuilder,
	})

	session := NewSession("sess-think-missing-artifact-proof", "agent-1", "TestBot")
	session.AddUserMessage("Create a Acme interview prep note in my Obsidian vault.")
	session.SetRequiredActionEvidence([]string{string(agenttools.OperationArtifactWrite)})

	action, err := loop.think(context.Background(), session)
	if err != nil {
		t.Fatalf("think: %v", err)
	}
	if action != ActionThink {
		t.Fatalf("action = %v, want ActionThink continuation", action)
	}
	artifact := session.ContinuationArtifact()
	if artifact == nil {
		t.Fatal("expected continuation artifact for missing artifact-write proof")
	}
	if !strings.Contains(artifact.RemainingWork, "artifact-write proof") {
		t.Fatalf("remaining work = %q, want artifact-write proof issue", artifact.RemainingWork)
	}
	if got := session.LastAssistantContent(); strings.Contains(got, "saved it") {
		t.Fatalf("think false write success was persisted despite missing proof: %q", got)
	}
}

func TestLoop_ThinkMissingWebReadProofContinuesInsteadOfFinalizing(t *testing.T) {
	contextBuilder := NewContextBuilder(DefaultContextConfig())
	mock := &requestCapturingCompleter{
		responses: []*llm.Response{{
			Content: "Error: Required live web evidence was not produced. Selected web-read tools were available, but no successful web-read tool call completed for this turn.",
		}},
	}
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything(),
		LLM:     mock,
		Context: contextBuilder,
	})

	session := NewSession("sess-think-missing-web-proof", "agent-1", "TestBot")
	session.AddUserMessage("What is the current weather in Springfield, Switzerland?")
	session.SetRequiredActionEvidence([]string{string(agenttools.OperationWebRead)})
	session.SetSelectedToolDefs([]llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "http_fetch"}}})

	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)

	action, err := loop.think(ctx, session)
	if err != nil {
		t.Fatalf("think: %v", err)
	}
	if action != ActionThink {
		t.Fatalf("action = %v, want ActionThink continuation", action)
	}
	artifact := session.ContinuationArtifact()
	if artifact == nil {
		t.Fatal("expected continuation artifact for missing web-read proof")
	}
	if !strings.Contains(artifact.RemainingWork, "web-read proof") {
		t.Fatalf("remaining work = %q, want web-read proof issue", artifact.RemainingWork)
	}
	if got := session.LastAssistantContent(); strings.Contains(got, "Required live web evidence was not produced") {
		t.Fatalf("generic framework blocker was persisted despite missing proof: %q", got)
	}
	assertRequiredActionEvidenceEvent(t, obs, "think_continues_execution", string(agenttools.OperationWebRead), []string{"http_fetch"})
}

func TestLoop_ReflectMissingWebReadProofContinuesInsteadOfFinalizing(t *testing.T) {
	contextBuilder := NewContextBuilder(DefaultContextConfig())
	mock := &requestCapturingCompleter{
		responses: []*llm.Response{{
			Content: "I can't look up live weather conditions or flight statuses.",
		}},
	}
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything(),
		LLM:     mock,
		Context: contextBuilder,
	})

	session := NewSession("sess-reflect-missing-web-proof", "agent-1", "TestBot")
	session.AddUserMessage("What is the current weather in Springfield, Switzerland?")
	session.SetRequiredActionEvidence([]string{string(agenttools.OperationWebRead)})
	session.SetSelectedToolDefs([]llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "http_fetch"}}})

	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)

	action, err := loop.reflect(ctx, session)
	if err != nil {
		t.Fatalf("reflect: %v", err)
	}
	if action != ActionThink {
		t.Fatalf("action = %v, want ActionThink continuation", action)
	}
	artifact := session.ContinuationArtifact()
	if artifact == nil {
		t.Fatal("expected continuation artifact for missing web-read proof")
	}
	if !strings.Contains(artifact.RemainingWork, "web-read proof") {
		t.Fatalf("remaining work = %q, want web-read proof issue", artifact.RemainingWork)
	}
	if got := session.LastAssistantContent(); strings.Contains(got, "can't look up") {
		t.Fatalf("reflection false capability denial was persisted despite missing proof: %q", got)
	}
	assertRequiredActionEvidenceEvent(t, obs, "reflection_continues_execution", string(agenttools.OperationWebRead), []string{"http_fetch"})
}
