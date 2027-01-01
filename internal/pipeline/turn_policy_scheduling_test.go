package pipeline

import (
	"context"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline/perception"
	"roboticus/internal/pipeline/tasksynth"
	"roboticus/internal/pipeline/turnpolicy"
	"roboticus/internal/session"
	"strings"
	"testing"
)

func TestDeriveTurnEnvelopePolicy_CronInventoryUsesFocusedSchedulingWithoutCreateClarification(t *testing.T) {
	prompt := "Please provide an inventory of the cron jobs that are or were scheduled for today"
	synthesis := tasksynth.SynthesizeTaskStateClassified(prompt, 2, nil, schedulingLeaningTurn)
	policy := turnpolicy.DeriveTurnEnvelopePolicyClassified(prompt, synthesis, perception.PerceptionArtifact{}, 2, schedulingLeaningTurn, core.TurnEnvelopesConfig{})
	if policy.ToolProfile != turnpolicy.ToolProfileFocusedScheduling {
		t.Fatalf("tool profile = %q, want %q", policy.ToolProfile, turnpolicy.ToolProfileFocusedScheduling)
	}
	if isUnderspecifiedCronCreate(prompt) {
		t.Fatal("cron inventory must not be treated as under-specified cron creation")
	}
}

func TestTurnEnvelopePolicy_ApplyToolPolicyLightweightSuppressesTools(t *testing.T) {
	sess := session.New("sess-1", "agent-1", "Test")
	stats, err := applyToolPolicy(context.Background(), turnpolicy.TurnEnvelopePolicy{
		Weight:                 turnpolicy.TurnWeightLight,
		LightweightToolSurface: true,
	}, sess, nil)
	if err != nil {
		t.Fatalf("applyToolPolicy: %v", err)
	}
	if got := len(sess.SelectedToolDefs()); got != 0 {
		t.Fatalf("selected tools = %d, want 0", got)
	}
	if stats.EmbeddingStatus != "policy_lightweight" {
		t.Fatalf("embedding status = %q, want policy_lightweight", stats.EmbeddingStatus)
	}
}

func TestTurnEnvelopePolicy_ContextSettingSuppressesActionTools(t *testing.T) {
	prompt := "For the rest of this session, 'quiet ticker' means a cron job every 5 minutes with the plain task payload record tick. Briefly acknowledge this setup."
	policy := turnpolicy.DeriveTurnEnvelopePolicy(prompt, tasksynth.SynthesizeTaskState(prompt, 2, nil), 2)
	if policy.Weight != turnpolicy.TurnWeightLight {
		t.Fatalf("weight = %q, want %q", policy.Weight, turnpolicy.TurnWeightLight)
	}
	if !policy.LightweightToolSurface {
		t.Fatal("context-setting policy should use lightweight tool surface")
	}
	if policy.AllowRetrieval {
		t.Fatal("context-setting policy should not widen into retrieval")
	}
	sess := session.New("sess-context", "agent-1", "Test")
	stats, err := applyToolPolicy(context.Background(), policy, sess, &countingPolicyPruner{
		pinned: []string{"cron", "list_directory"},
		fn: func(_ context.Context, _ *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
			return []llm.ToolDef{
				{Type: "function", Function: llm.ToolFuncDef{Name: "cron"}},
				{Type: "function", Function: llm.ToolFuncDef{Name: "list_directory"}},
			}, agenttools.ToolSearchStats{CandidatesSelected: 2}, nil
		},
	})
	if err != nil {
		t.Fatalf("applyToolPolicy: %v", err)
	}
	if got := len(sess.SelectedToolDefs()); got != 0 {
		t.Fatalf("selected tools = %d, want 0", got)
	}
	if stats.EmbeddingStatus != "policy_lightweight" {
		t.Fatalf("embedding status = %q, want policy_lightweight", stats.EmbeddingStatus)
	}
}

func TestTurnEnvelopePolicy_LightweightDoesNotSuppressPinnedWebTool(t *testing.T) {
	sess := session.New("sess-web", "agent-1", "Test")
	sess.AddUserMessage("see if you can use the ghola tool to pull the main page of www.metacritic.com")
	pruner := &countingPolicyPruner{
		pinned: []string{"ghola"},
		fn: func(_ context.Context, _ *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
			return []llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "ghola"}}}, agenttools.ToolSearchStats{
				CandidatesSelected: 1,
				EmbeddingStatus:    "ok",
			}, nil
		},
	}

	stats, err := applyToolPolicy(context.Background(), turnpolicy.TurnEnvelopePolicy{
		Weight:                 turnpolicy.TurnWeightLight,
		LightweightToolSurface: true,
		MaxTools:               1,
	}, sess, pruner)
	if err != nil {
		t.Fatalf("applyToolPolicy: %v", err)
	}
	got := sess.SelectedToolDefs()
	if len(got) != 1 || got[0].Function.Name != "ghola" {
		t.Fatalf("selected tools = %+v, want pinned ghola", got)
	}
	if stats.EmbeddingStatus == "policy_lightweight" {
		t.Fatal("pinned web tool must not be bypassed by lightweight suppression")
	}
}

func TestEffectiveTurnPolicyContent_CorrectionInheritsFreshExternalObligation(t *testing.T) {
	sess := session.New("s1", "default", "Duncan")
	priorTurn := "Duncan, please check the current weather for Springfield, Switzerland and Geneva to Dubai flight disruptions today."
	sess.AddUserMessage(priorTurn)
	sess.AddAssistantMessage("I searched the wrong place.", nil)
	correction := "I think we have our wires crossed. I asked for Springfield, M-E-Y-R-I-N. There is no Tehran Switzerland."

	policyContent := resolvedPolicyContent(sess, correction, priorTurn)
	if policyContent == correction {
		t.Fatal("correction did not inherit prior live-info context")
	}
	synthesis := tasksynth.SynthesizeTaskState(correction, 2, []string{"web search current weather forecast news flight status"})
	got := turnpolicy.DeriveTurnEnvelopePolicyClassified(policyContent, synthesis, perception.BuildPerceptionClassified(policyContent, synthesis, liveWebLeaningTurn), 2, liveWebLeaningTurn, core.TurnEnvelopesConfig{})
	if got.ToolProfile != turnpolicy.ToolProfileFocusedWebRead {
		t.Fatalf("ToolProfile = %q, want %q", got.ToolProfile, turnpolicy.ToolProfileFocusedWebRead)
	}
	if got.LightweightToolSurface {
		t.Fatal("live-info correction must not suppress web-read tools")
	}
}

func TestEffectiveTurnPolicyContent_SpelledPlaceCorrectionInheritsFreshExternalObligation(t *testing.T) {
	sess := session.New("s1", "default", "Duncan")
	priorTurn := "Duncan, tell me about the weather for the next week in Marin, Switzerland, and what impact if any it might have on flights from Geneva to Dubai."
	sess.AddUserMessage(priorTurn)
	sess.AddAssistantMessage("I checked the wrong place.", nil)
	correction := "The town name is Merin, M-E-Y-R-I-N, not M-A-Y-R-I-N."

	policyContent := resolvedPolicyContent(sess, correction, priorTurn)
	if policyContent == correction {
		t.Fatal("spelled place correction did not inherit prior live-info context")
	}
	if !strings.Contains(policyContent, "flights from Geneva to Dubai") {
		t.Fatalf("policy content did not retain prior live-info request: %q", policyContent)
	}
	synthesis := tasksynth.SynthesizeTaskState(correction, 2, []string{"web search current weather forecast flight status"})
	got := turnpolicy.DeriveTurnEnvelopePolicyClassified(policyContent, synthesis, perception.BuildPerceptionClassified(policyContent, synthesis, liveWebLeaningTurn), 2, liveWebLeaningTurn, core.TurnEnvelopesConfig{})
	if got.ToolProfile != turnpolicy.ToolProfileFocusedWebRead {
		t.Fatalf("ToolProfile = %q, want %q", got.ToolProfile, turnpolicy.ToolProfileFocusedWebRead)
	}
}

func TestEffectiveTurnPolicyContent_GreetingDoesNotInheritFreshExternalObligation(t *testing.T) {
	sess := session.New("s1", "default", "Duncan")
	priorTurn := "What is the current weather in Springfield, Switzerland?"
	sess.AddUserMessage(priorTurn)
	sess.AddAssistantMessage("It looks stormy.", nil)
	greeting := "Hello Duncan, how are you?"

	// The gate rejects the greeting before the walk, so the prior turn is never
	// resolved even though the stub head would call it live-web.
	if got := resolvedPolicyContent(sess, greeting, priorTurn); got != greeting {
		t.Fatalf("greeting inherited prior live-info context: %q", got)
	}
}
