package pipeline

import (
	agenttools "kopos/internal/agent/tools"
	"kopos/internal/llm"
	"kopos/internal/pipeline/guards"
	"kopos/internal/pipeline/retrypolicy"
	"kopos/internal/pipeline/tasksynth"
	"kopos/internal/pipeline/turnpolicy"
	"testing"
)

func TestDeriveTurnEnvelopePolicy_ArtifactWriteRequiredAcrossClassifiedIntents(t *testing.T) {
	// An explicit artifact-write turn must carry RequireArtifactWrite (-> the
	// write-tool pin) regardless of how synthesis labels the intent. Live
	// freeze-break soak: the write prompt classified as "general", so
	// RequireArtifactWrite was never set and write_file was pruned off the surface.
	prompt := "Create a short Markdown note at tmp/x.md about a topic. Actually write the file and only report success after the write is verified."
	for _, intent := range []string{"task", "general", "conversational"} {
		pol := turnpolicy.DeriveTurnEnvelopePolicy(prompt, tasksynth.TaskSynthesis{Intent: intent, Complexity: "moderate", PlannedAction: "respond_directly"}, 2)
		if !pol.RequireArtifactWrite {
			t.Fatalf("intent=%s: artifact-write turn must set RequireArtifactWrite", intent)
		}
		ev := requiredActionEvidenceForTurnPolicy(pol)
		found := false
		for _, e := range ev {
			if e == "artifact_write" {
				found = true
			}
		}
		if !found {
			t.Fatalf("intent=%s: required-action evidence must include artifact_write; got %v", intent, ev)
		}
	}
}

func TestFilterToolDefsForPolicy_DelegationProfileKeepsSubagentTools(t *testing.T) {
	defs := []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "orchestrate-subagents"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "compose-subagent"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "http_fetch"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "write_file"}},
	}
	policy := turnpolicy.TurnEnvelopePolicy{ToolProfile: turnpolicy.ToolProfileFocusedDelegation, MaxTools: 8}
	filtered, _ := filterToolDefsForPolicy(defs, policy, map[string]struct{}{})
	got := map[string]bool{}
	for _, d := range filtered {
		got[d.Function.Name] = true
	}
	if !got["orchestrate-subagents"] || !got["compose-subagent"] {
		t.Fatalf("delegation profile must retain orchestration tools; got %v", got)
	}
	if got["write_file"] {
		t.Error("delegation profile should drop unrelated artifact-write tools")
	}
}

func TestFilterToolDefsForPolicy_PreservesRequestToolsBootstrapWithoutPin(t *testing.T) {
	// request_tools is the universal catalog-hydration bootstrap. A focused
	// profile must never filter it out — even unpinned — or the model can see
	// catalog tools yet never load them. Live regression: the delegation turn
	// had orchestrate-subagents in the catalog but request_tools was rejected
	// off the surface, so the model could never hydrate it and thrashed.
	defs := []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "request_tools"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "write_file"}},
	}
	policy := turnpolicy.TurnEnvelopePolicy{ToolProfile: turnpolicy.ToolProfileFocusedDelegation, MaxTools: 8}
	filtered, _ := filterToolDefsForPolicy(defs, policy, map[string]struct{}{})
	got := map[string]bool{}
	for _, d := range filtered {
		got[d.Function.Name] = true
	}
	if !got["request_tools"] {
		t.Fatal("request_tools (catalog bootstrap) must survive focused-profile filtering even without a pin")
	}
}

// TestWidenedSurfaceExcludesAuthorityMutation pins ABORT v1.3.5 finding 2: the widen
// recovers the model's blocked NON-authority tool (write_file) but must NOT newly admit
// an authority-mutating tool (ingest_policy) that the focused envelope deliberately
// confined — the model never reached for authority mutation, and the widen must not lift
// that confinement (it is a focus relaxation, not a security-boundary relaxation).
func TestWidenedSurfaceExcludesAuthorityMutation(t *testing.T) {
	narrow := turnpolicy.TurnEnvelopePolicy{Weight: turnpolicy.TurnWeightStandard, ToolProfile: turnpolicy.ToolProfileFocusedScheduling, MaxTools: 4, AllowRetryExpansion: true}
	w := narrow.Expanded()
	if !w.WidenedSurface {
		t.Fatal("Expanded() must mark the widened surface so the authority-mutation exclusion applies")
	}
	defs := []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "write_file"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "ingest_policy"}},
	}
	filtered, _ := filterToolDefsForPolicy(defs, w, map[string]struct{}{})
	got := map[string]bool{}
	for _, d := range filtered {
		got[d.Function.Name] = true
	}
	if !got["write_file"] {
		t.Error("widen must keep the non-authority tool the model needed (write_file)")
	}
	if got["ingest_policy"] {
		t.Error("widen must NOT admit an authority-mutating tool (ingest_policy)")
	}
}

func TestRequestedActionClasses_SchedulingComesFromPolicyEvidence(t *testing.T) {
	// KOP-428: the fallback no longer reads scheduler keywords from the prompt. The turn
	// policy records OperationScheduling in RequiredActionEvidence when it routes a
	// scheduling turn; with no evidence, a cron-worded prompt names no scheduling class.
	ctx := &guards.GuardContext{UserPrompt: "list the cron jobs and remove the quiet ticker"}
	for _, c := range retrypolicy.RequestedActionClasses(ctx) {
		if c == agenttools.OperationScheduling {
			t.Fatalf("scheduling class must come from policy evidence, not prompt keywords")
		}
	}
	ctx.RequiredActionEvidence = []string{string(agenttools.OperationScheduling)}
	got := retrypolicy.RequestedActionClasses(ctx)
	if len(got) != 1 || got[0] != agenttools.OperationScheduling {
		t.Fatalf("policy evidence must carry the scheduling class; got %v", got)
	}
}
