package pipeline

import (
	"context"
	"strings"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline/classify"
	"roboticus/internal/pipeline/perception"
	"roboticus/internal/pipeline/tasksynth"
	"roboticus/internal/pipeline/trace"
	"roboticus/internal/pipeline/turndiag"
	"roboticus/internal/pipeline/turnpolicy"
	"roboticus/internal/session"
)

func TestTurnPolicy_LocalIntegrationHealthIsNotFocusedWebRead(t *testing.T) {
	prompt := "Check the health of all integrations."
	// Simulate the embedder head misclassifying "check the health of all integrations" as live-web.
	liveWebCl := classify.TurnClassification{
		Classified:    true,
		LiveWebMargin: classify.TurnLiveWebThreshold + 0.15,
	}
	synth := tasksynth.SynthesizeTaskStateClassified(prompt, 0, nil, liveWebCl)
	percept := perception.BuildPerceptionClassified(prompt, synth, liveWebCl)
	if percept.SourceOfTruth == perception.SourceExternal {
		t.Fatalf("SourceOfTruth = %q, want non-external for local integration health request", percept.SourceOfTruth)
	}
	policy := turnpolicy.DeriveTurnEnvelopePolicyClassified(prompt, synth, percept, 0, liveWebCl, core.TurnEnvelopesConfig{})
	if policy.ToolProfile == turnpolicy.ToolProfileFocusedWebRead {
		t.Fatalf("ToolProfile = %q, must not classify local integration health as focused_web_read (reason=%q)", policy.ToolProfile, policy.Reason)
	}

	// Verify get_channel_health stays on the tool surface.
	sess := NewSession("sess-local-health", "agent-1", "Test")
	pruner := &countingPolicyPruner{
		fn: func(_ context.Context, _ *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
			return []llm.ToolDef{
				{Type: "function", Function: llm.ToolFuncDef{Name: "get_channel_health"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "get_runtime_context"}},
			}, agenttools.ToolSearchStats{CandidatesSelected: 2, EmbeddingStatus: "ok"}, nil
		},
	}
	if _, err := applyToolPolicy(context.Background(), policy, sess, pruner); err != nil {
		t.Fatalf("applyToolPolicy: %v", err)
	}
	found := false
	for _, d := range sess.SelectedToolDefs() {
		if d.Function.Name == "get_channel_health" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("get_channel_health missing from selected tool surface: %+v", sess.SelectedToolDefs())
	}
}

func TestTurnPolicy_BitcoinPriceNegativeControlRemainsFocusedWebRead(t *testing.T) {
	prompt := "What is the current price of bitcoin?"
	liveWebCl := classify.TurnClassification{
		Classified:    true,
		LiveWebMargin: classify.TurnLiveWebThreshold + 0.15,
	}
	synth := tasksynth.SynthesizeTaskStateClassified(prompt, 0, nil, liveWebCl)
	percept := perception.BuildPerceptionClassified(prompt, synth, liveWebCl)
	policy := turnpolicy.DeriveTurnEnvelopePolicyClassified(prompt, synth, percept, 0, liveWebCl, core.TurnEnvelopesConfig{})
	if policy.ToolProfile != turnpolicy.ToolProfileFocusedWebRead {
		t.Fatalf("negative control failed: ToolProfile = %q, want %q", policy.ToolProfile, turnpolicy.ToolProfileFocusedWebRead)
	}
}

func TestFocusedWebReadExecutionNote_AllowsOtherSelectedTools(t *testing.T) {
	sess := NewSession("sess-other-tools", "agent-1", "Test")
	sess.SetSelectedToolDefs([]llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "get_channel_health"}},
	})
	note := focusedWebReadExecutionNote(sess)
	if !strings.Contains(note, "other available tools on the surface") {
		t.Fatalf("expected note to allow using other available tools, got: %q", note)
	}
	if strings.Contains(note, "This turn requires live public web evidence, but no web-read tool is selected. State that you cannot") {
		t.Fatalf("note must not order a blanket refusal when other tools are selected: %q", note)
	}
}

func TestStageDecomposition_RecordsTurnPolicyDiagnosticEvent(t *testing.T) {
	pipe := New(PipelineDeps{})
	sess := NewSession("sess-policy-diag", "agent-1", "Test")
	dr := turndiag.NewTurnDiagnosticsRecorder("turn-policy-1", sess.ID, "benchmark")
	pc := &pipelineContext{
		session: sess,
		content: "Check the health of all integrations.",
		tr:      trace.NewTraceRecorder(),
		dr:      dr,
		cfg:     PresetBenchmark(),
	}
	pipe.stageDecomposition(context.Background(), pc)

	_, events := dr.Finish("ok")
	var found bool
	for _, ev := range events {
		if ev.Type == "turn_policy_resolved" {
			found = true
			for _, key := range []string{"tool_profile", "reason", "source_of_truth", "leans_live_web"} {
				if _, ok := ev.Details[key]; !ok {
					t.Fatalf("turn_policy_resolved missing %q: %+v", key, ev.Details)
				}
			}
		}
	}
	if !found {
		t.Fatal("expected turn_policy_resolved diagnostic event")
	}
}
