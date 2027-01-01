package pipeline

import (
	"context"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline/turnpolicy"
	"roboticus/internal/session"
)

// floorTestPruner selects a NON-floor toolset and supplies the mandatory floor,
// so the test proves applyToolPolicy injects the floor even when the pruner
// selected none of it.
type floorTestPruner struct{}

func (floorTestPruner) PruneTools(_ context.Context, _ *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
	return []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "write_file"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "bash"}},
	}, agenttools.ToolSearchStats{CandidatesSelected: 2, EmbeddingStatus: "ok"}, nil
}

func (floorTestPruner) MandatoryFloorDefs() []llm.ToolDef {
	return []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "request_tools"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "recall_memory"}},
	}
}

// TestApplyToolPolicy_MandatoryFloorOnEveryEnvelope pins the firm operator
// invariant: request_tools and recall_memory must be on the surface for EVERY
// envelope/policy reason — never prunable by the lightweight surface, a focused
// profile's admit list, MaxTools truncation, the widened surface, or read-only
// confinement. The keystone fix for the tool-starvation lockout / false-confession
// cascade (request_tools denied 372x overnight while surface_widen_signaled fired).
func TestApplyToolPolicy_MandatoryFloorOnEveryEnvelope(t *testing.T) {
	policies := map[string]turnpolicy.TurnEnvelopePolicy{
		"lightweight-zero":    {LightweightToolSurface: true, MaxTools: 0},
		"lightweight-nonzero": {LightweightToolSurface: true, MaxTools: 2},
		"focused-web-read":    {ToolProfile: turnpolicy.ToolProfileFocusedWebRead},
		"focused-delegation":  {ToolProfile: turnpolicy.ToolProfileFocusedDelegation, MaxTools: 8},
		"focused-inspection":  {ToolProfile: turnpolicy.ToolProfileFocusedInspection, MaxTools: 1},
		"widened-default":     {WidenedSurface: true},
		"standard":            {Weight: turnpolicy.TurnWeightStandard, MaxTools: 4},
	}
	for name, policy := range policies {
		t.Run(name, func(t *testing.T) {
			sess := session.New("sess-floor-"+name, "agent-1", "Test")
			if _, err := applyToolPolicy(context.Background(), policy, sess, floorTestPruner{}); err != nil {
				t.Fatalf("applyToolPolicy: %v", err)
			}
			names := map[string]bool{}
			for _, d := range sess.SelectedToolDefs() {
				names[d.Function.Name] = true
			}
			for _, floor := range []string{"request_tools", "recall_memory"} {
				if !names[floor] {
					t.Errorf("envelope %q dropped mandatory floor tool %q; surface=%v",
						name, floor, toolDefNamesForPolicy(sess.SelectedToolDefs()))
				}
			}
		})
	}
}
