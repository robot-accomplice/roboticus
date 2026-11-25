// Code organization: test file split by responsibility (~500-line cap).
package agent

import (
	"strings"
	"testing"

	agenttools "kopos/internal/agent/tools"
	"kopos/internal/llm"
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

	instruction, constrained, surfaceGap := constrainRequestToolsForArtifactWritePhase(sess, req)
	if !constrained {
		t.Fatal("expected artifact-write phase to narrow request tools")
	}
	if surfaceGap != "" {
		t.Fatalf("surfaceGap = %q, want none when a write tool is on the surface", surfaceGap)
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

	instruction, constrained, _ := constrainRequestToolsForArtifactWritePhase(sess, req)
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
	// A REAL registry, so the pin has something to pin. The phase no longer issues its
	// directive when it cannot put the tool on the surface: steering toward a tool the model
	// cannot see produces narration, which is the failure this phase exists to stop.
	reg := NewToolRegistry()
	reg.Register(&agenttools.OrchestrateSubagentsTool{})

	instruction, constrained, surfaceGap := constrainRequestToolsForDelegationPhase(sess, req, reg)
	if !constrained {
		t.Fatal("expected delegation phase to fire after compose-without-orchestrate")
	}
	if surfaceGap != "" {
		t.Fatalf("surfaceGap = %q, want none when the tool could be pinned", surfaceGap)
	}
	if !strings.Contains(instruction, "orchestrate-subagents tool call") {
		t.Fatalf("instruction = %q, want orchestrate-subagents steer", instruction)
	}

	// Once orchestrate-subagents has actually run, the action is satisfied — no steer.
	sess.AddToolResult("c2", "orchestrate-subagents", `{"started":true}`, false)
	if _, constrained, _ := constrainRequestToolsForDelegationPhase(sess, req, reg); constrained {
		t.Fatal("delegation phase must not fire once orchestrate-subagents has succeeded")
	}
}

// (removed) TestLoop_{Think,Reflect}Missing{ArtifactWrite,WebRead}ProofContinuesInsteadOfFinalizing:
// these asserted that think and reflect refused to finalize without artifact-write or web-read proof.
// Those evidence gates were deleted in 5973a186 ("shaping, not guards"): the first request is shaped
// so the model makes the call, and a turn is not held back by a post-hoc proof check.
