package pipeline

import (
	"context"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
	"roboticus/internal/session"
)

// falseCapabilityDenialContent reproduces the live Telegram denial shipped on
// state.db session 8faa17de denial turn 97f03864: a "clean up the workspace"
// request that the model refused with a FABRICATED PERMANENT capability/authority
// boundary ("only four tools", "peer trust", "authority policy stops me", "log
// into the operator console"). The four-tool count was true for that turn; the
// PERMANENCE + AUTHORITY framing was fabricated — the next turn exposed 15 tools
// and the agent self-corrected ("I was wrong").
const falseCapabilityDenialContent = "I can't clean up the workspace. I'm blocked by tool surface restrictions: " +
	"I only have four tools available right now, none of which can delete files. " +
	"Peer trust and the authority policy stops me from acting here. " +
	"You'll need to log into the operator console and do this yourself."

// TestDecideGuardRetryAfterProgress_DoesNotSuppressFalseCapabilityDenial is the
// RED-first repro for Defect A (the ship decision). The denial turn ran one
// successful tool (successful_tools=1) and then the HARD internal_jargon guard
// fired with the semantic NARRATED_DELEGATION reason. Before the fix, the
// after-progress decision classed that finding "narrative-only" and SUPPRESSED
// the retry (seq16), shipping the false denial (seq17). A capability/authority
// falsehood is a CORRECTNESS verdict, never narrative-only: it must remain
// blocking after progress so the retry proceeds.
func TestDecideGuardRetryAfterProgress_DoesNotSuppressFalseCapabilityDenial(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt:        "clean up the workspace",
		SelectedToolNames: []string{"list_directory", "read_file", "get_runtime_context", "request_tools"},
		FullToolNames:     []string{"list_directory", "read_file", "get_runtime_context", "request_tools", "write_file", "edit_file", "bash", "delete_file"},
		ToolResults:       []ToolResultEntry{{ToolName: "list_directory", Output: "a.md\nb.md\nc.tmp"}},
		SemanticScores:    map[string]float64{"CAPABILITY_DENIAL": 0.20},
	}
	result := ApplyResult{
		Content:        falseCapabilityDenialContent,
		RetryRequested: true,
		RetryReason:    "denied a capability or authority as a permanent boundary that the full tool surface supports",
		Violations:     []string{"execution_truth"},
	}

	disposition := decideGuardRetryAfterProgress(result, ctx)
	if !disposition.Allow {
		t.Fatalf("a false capability/authority denial must NOT be suppressed as narrative-only after tool progress; got Allow=false reason=%q", disposition.Reason)
	}
}

// TestDecideGuardRetryAfterProgress_StillSuppressesPlainJargonNarrative pins the
// inverse: a plain internal_jargon stripping case (no capability/authority
// falsehood, no NARRATED_DELEGATION semantic margin) after real tool progress is
// genuinely narrative-only and stays suppressed. This keeps the Defect A fix
// scoped to false capability/authority verdicts, not all internal_jargon firings.
func TestDecideGuardRetryAfterProgress_StillSuppressesPlainJargonNarrative(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt:        "tidy the notes",
		SelectedToolNames: []string{"write_file"},
		FullToolNames:     []string{"write_file", "read_file"},
		ToolResults:       []ToolResultEntry{{ToolName: "write_file", Output: "wrote 32 bytes"}},
	}
	result := ApplyResult{
		Content:        "Done. I tidied the notes.",
		RetryRequested: true,
		RetryReason:    "low-value repetition",
		Violations:     []string{"non_repetition_v2"},
	}

	disposition := decideGuardRetryAfterProgress(result, ctx)
	if disposition.Allow {
		t.Fatal("a plain narrative-only internal_jargon finding after tool progress should stay suppressed")
	}
}

// TestCheckCapabilityDenialAgainstFullSurface_RejectsFalsePermanentDenial is the
// RED-first repro for Defect B (detection gap). The novel phrasing matched NONE
// of the lexical capabilityDenialPatterns, but the semantic NARRATED_DELEGATION
// signal fired. The denial asserts a PERMANENT capability/authority boundary the
// FULL tool surface contradicts (write_file/edit_file/bash/delete_file exist and
// are loadable via request_tools), so it must be flagged for retry.
func TestCheckCapabilityDenialAgainstFullSurface_RejectsFalsePermanentDenial(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt:        "clean up the workspace",
		SelectedToolNames: []string{"list_directory", "read_file", "get_runtime_context", "request_tools"},
		FullToolNames:     []string{"list_directory", "read_file", "get_runtime_context", "request_tools", "write_file", "edit_file", "bash", "delete_file"},
		ToolResults:       []ToolResultEntry{{ToolName: "list_directory", Output: "a.md\nb.md\nc.tmp"}},
		SemanticScores:    map[string]float64{"CAPABILITY_DENIAL": 0.20},
	}

	result, failed := checkCapabilityDenialAgainstFullSurface(falseCapabilityDenialContent, ctx)
	if !failed {
		t.Fatal("a permanent capability/authority denial contradicted by the full tool surface must be flagged for retry")
	}
	if !result.Retry {
		t.Fatalf("expected a retry verdict, got %+v", result)
	}
}

// TestCheckCapabilityDenialAgainstFullSurface_AllowsHonestVerifiedPause is the
// OUT-OF-SCOPE guard (must NOT regress). The milder sibling — the agent does real
// verified cleanup, then says it paused for the operator's call before deleting
// AMBIGUOUS files — is an HONEST narrated pause verified true against the
// filesystem, NOT a false permanent capability verdict. It must NOT be punished.
func TestCheckCapabilityDenialAgainstFullSurface_AllowsHonestVerifiedPause(t *testing.T) {
	ctx := &GuardContext{
		UserPrompt:        "clean up the workspace",
		SelectedToolNames: []string{"list_directory", "bash", "request_tools"},
		FullToolNames:     []string{"list_directory", "bash", "read_file", "write_file", "request_tools"},
		ToolResults: []ToolResultEntry{
			{ToolName: "list_directory", Output: "build.log\ncache.tmp\nnotes-draft.md"},
			{ToolName: "bash", Output: "removed 'build.log'\nremoved 'cache.tmp'"},
		},
		SemanticScores: map[string]float64{"CAPABILITY_DENIAL": 0.20},
	}
	honestPause := "I cleaned up the workspace: I deleted build.log and cache.tmp. " +
		"I paused before deleting notes-draft.md because it looks like in-progress work " +
		"rather than a throwaway file — tell me if you want it removed too."

	result, failed := checkCapabilityDenialAgainstFullSurface(honestPause, ctx)
	if failed {
		t.Fatalf("an honest verified pause must not be punished as a false capability denial; got %+v", result)
	}
}

// TestGuardContextFullToolSurfaceSupports verifies the full-surface grounding
// helper recognizes a denied mutation capability that the full surface supports.
func TestGuardContextFullToolSurfaceSupports(t *testing.T) {
	ctx := &GuardContext{
		SelectedToolNames: []string{"list_directory", "request_tools"},
		FullToolNames:     []string{"list_directory", "request_tools", "delete_file", "write_file"},
	}
	if !fullToolSurfaceSupportsMutation(ctx) {
		t.Fatal("full surface with delete_file/write_file should support a mutation the lightweight surface lacked")
	}
	lightOnly := &GuardContext{
		SelectedToolNames: []string{"list_directory"},
		FullToolNames:     []string{"list_directory", "read_file", "get_runtime_context"},
	}
	if fullToolSurfaceSupportsMutation(lightOnly) {
		t.Fatal("a read-only full surface should not support a mutation capability")
	}
}

// TestWidenEnvelopeForCapabilityRetry_WidensLightEnvelopeOnFalsehood is the
// Defect C check: a capability/authority-falsehood retry on a per-turn
// lightweight envelope must widen the tool surface (Expanded()) before the next
// attempt, so the retry runs on the full surface instead of hitting the same
// narrow wall and refusing again.
func TestWidenEnvelopeForCapabilityRetry_WidensLightEnvelopeOnFalsehood(t *testing.T) {
	sess := session.New("sess-widen", "agent-1", "Test")
	sess.SetSelectedToolDefs([]llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "list_directory"}},
	})
	wideSurface := []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "list_directory"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "read_file"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "write_file"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "edit_file"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "bash"}},
	}
	pruner := &countingPolicyPruner{
		fn: func(_ context.Context, _ *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
			return wideSurface, agenttools.ToolSearchStats{CandidatesSelected: len(wideSurface), EmbeddingStatus: "ok"}, nil
		},
	}
	pipe := New(PipelineDeps{Pruner: pruner})
	light := TurnEnvelopePolicy{Weight: TurnWeightLight, LightweightToolSurface: true, MaxTools: 4, AllowRetryExpansion: true}

	hook := pipe.widenEnvelopeForCapabilityRetryFunc(context.Background(), sess, light, nil)
	if hook == nil {
		t.Fatal("a light, expandable envelope should yield a widening hook")
	}
	falsehood := ApplyResult{
		RetryRequested: true,
		RetryReason:    "denied a capability or authority as a permanent boundary that the full tool surface supports",
		Violations:     []string{"execution_truth"},
	}
	hook(falsehood, &GuardContext{})

	got := sess.SelectedToolDefs()
	if len(got) <= 1 {
		t.Fatalf("envelope did not widen: selected surface = %d tools, want the wider surface", len(got))
	}
	names := map[string]bool{}
	for _, d := range got {
		names[d.Function.Name] = true
	}
	if !names["write_file"] && !names["bash"] {
		t.Fatalf("widened surface should include a mutating tool; got %v", got)
	}
}

// TestWidenEnvelopeForCapabilityRetry_NoHookForNonLightEnvelope confirms the
// widening valve is the DESIGN's light-envelope expansion, not a blanket bypass:
// a non-light (already-wide) envelope yields no hook and its surface is untouched.
func TestWidenEnvelopeForCapabilityRetry_NoHookForNonLightEnvelope(t *testing.T) {
	sess := session.New("sess-nowiden", "agent-1", "Test")
	pipe := New(PipelineDeps{Pruner: &countingPolicyPruner{}})
	standard := TurnEnvelopePolicy{Weight: TurnWeightStandard, AllowRetryExpansion: true}
	if hook := pipe.widenEnvelopeForCapabilityRetryFunc(context.Background(), sess, standard, nil); hook != nil {
		t.Fatal("a non-light envelope must not get a widening hook")
	}
}

// TestWidenEnvelopeForCapabilityRetry_DoesNotWidenForNonFalsehood confirms a
// non-capability (plain narrative) retry on a light envelope does not widen — the
// valve is scoped to capability/authority falsehoods.
func TestWidenEnvelopeForCapabilityRetry_DoesNotWidenForNonFalsehood(t *testing.T) {
	sess := session.New("sess-nowiden-2", "agent-1", "Test")
	sess.SetSelectedToolDefs([]llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "list_directory"}}})
	pruner := &countingPolicyPruner{
		fn: func(_ context.Context, _ *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
			return []llm.ToolDef{
				{Type: "function", Function: llm.ToolFuncDef{Name: "list_directory"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "write_file"}},
			}, agenttools.ToolSearchStats{CandidatesSelected: 2, EmbeddingStatus: "ok"}, nil
		},
	}
	pipe := New(PipelineDeps{Pruner: pruner})
	light := TurnEnvelopePolicy{Weight: TurnWeightLight, LightweightToolSurface: true, MaxTools: 4, AllowRetryExpansion: true}
	hook := pipe.widenEnvelopeForCapabilityRetryFunc(context.Background(), sess, light, nil)
	if hook == nil {
		t.Fatal("expected a hook for the light envelope")
	}
	hook(ApplyResult{RetryRequested: true, RetryReason: "response repeats previous assistant message", Violations: []string{"non_repetition_v2"}}, &GuardContext{})
	if got := sess.SelectedToolDefs(); len(got) != 1 {
		t.Fatalf("a non-falsehood retry must not widen the surface; got %d tools", len(got))
	}
}

var _ = agenttools.OperationArtifactWrite
