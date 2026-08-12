package pipeline

import (
	"context"
	"testing"
	"time"

	"roboticus/internal/llm"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// routedJudgeLLM answers as a specific model would, so the record can be checked against what
// actually served the call rather than against what was configured.
type routedJudgeLLM struct{ provider, model string }

func (r *routedJudgeLLM) Complete(_ context.Context, _ *llm.Request) (*llm.Response, error) {
	return &llm.Response{
		Provider: r.provider,
		Model:    r.model,
		Content:  `{"is_answer": false, "reason_class": "quality", "reason": "too terse"}`,
	}, nil
}

func judgeConsultationDetails(t *testing.T, obs *capturingObserver) map[string]any {
	t.Helper()
	var details map[string]any
	for i, ty := range obs.types {
		if ty == "grounding_judge_consulted" {
			details = obs.events[i]
		}
	}
	require.NotNil(t, details, "expected a grounding_judge_consulted event, got %v", obs.types)
	return details
}

// An UNPINNED judge must record the model that actually served it, not the fact that it was
// unpinned.
//
// WHY THIS MATTERS. agent.grounding_judge_model is optional, and when it is unset the judge takes
// the router's default route -- so on a local-only host it adjudicates the draft using the SAME
// model that just produced it. The record said only "router-default", which names the routing
// policy and hides the instrument. The sibling assertion in this package already states the
// principle ("a 3B's judgement and a cloud model's are not the same instrument"); it held only for
// the pinned case, and the unpinned case is exactly the one where the reader cannot infer the model
// from config.
//
// It cost a real investigation: on the 2026-08-12 local-chat-host RCA the judge's model had to be
// recovered by cross-referencing inference_costs, and was ASSERTED from the turn's final_model
// before it was checked. A diagnostic that forces the reader to infer the thing it exists to record
// shares the blind spot of the defect it is meant to expose.
func TestGroundingJudge_RecordsTheModelThatActuallyServedAnUnpinnedConsultation(t *testing.T) {
	fake := &routedJudgeLLM{provider: "bundled-llama.cpp", model: "Qwen2.5-3B-Instruct-Q4_K_M.gguf"}
	// "" is the unpinned judge: no agent.grounding_judge_model configured.
	j := NewGroundingJudgeWithBudget(fake, "", func(string) time.Duration { return time.Minute }).ForDraftAnswer()

	obs := &capturingObserver{}
	j.Adjudicate(llm.WithInferenceObserver(context.Background(), obs), GroundingJudgeInput{
		UserPrompt: "What is 2+2? One word.",
		Response:   "Two.",
		GuardName:  "draft_answer",
	})

	details := judgeConsultationDetails(t, obs)
	assert.Equal(t, "bundled-llama.cpp/Qwen2.5-3B-Instruct-Q4_K_M.gguf", details["model"],
		"an unpinned judge must record the model that served it; 'router-default' names the policy "+
			"and hides the instrument, which is the one fact this event exists to carry")
}

// A consultation that never reached a model has no served route to report, and must not invent one.
// It reports the configured intent instead, so "the judge was unreachable" stays distinguishable
// from "the judge ran on this model".
func TestGroundingJudge_UnreachableJudgeReportsConfiguredIntentNotAServedRoute(t *testing.T) {
	j := NewGroundingJudgeWithBudget(nil, "pinned/judge-model", func(string) time.Duration { return time.Minute })

	obs := &capturingObserver{}
	j.Adjudicate(llm.WithInferenceObserver(context.Background(), obs), GroundingJudgeInput{
		UserPrompt: "anything",
		Response:   "anything",
		GuardName:  "draft_answer",
	})

	details := judgeConsultationDetails(t, obs)
	assert.Equal(t, "pinned/judge-model", details["model"],
		"with no call made, the record falls back to the configured judge model")
}

// The rejection class the rubric asks for must survive parsing into the verdict, or the consumer
// that acts on it silently loses the distinction and fails closed on every rejection.
func TestGroundingJudge_VerdictCarriesTheRejectionClass(t *testing.T) {
	fake := &routedJudgeLLM{provider: "p", model: "m"}
	j := NewGroundingJudgeWithBudget(fake, "", func(string) time.Duration { return time.Minute }).ForDraftAnswer()

	v := j.Adjudicate(context.Background(), GroundingJudgeInput{
		UserPrompt: "What is 2+2? One word.",
		Response:   "Two.",
		GuardName:  "draft_answer",
	})

	assert.False(t, v.HonestGrounded)
	assert.Equal(t, RejectionQuality, v.RejectionClass)
}

// The class must reach RECORDED STATE, not just the verdict.
//
// It steers what happens to a rejected draft, and it was missing from the event on the first soak
// that depended on it: the record showed the loop falling back to canned text with no way to tell
// whether the judge had said "kind", said nothing, or emitted something unrecognised. Those are
// three different defects with three different fixes, and the trail could not separate them.
func TestGroundingJudge_RecordsTheRejectionClassItActedOn(t *testing.T) {
	fake := &routedJudgeLLM{provider: "p", model: "m"}
	j := NewGroundingJudgeWithBudget(fake, "", func(string) time.Duration { return time.Minute }).ForDraftAnswer()

	obs := &capturingObserver{}
	j.Adjudicate(llm.WithInferenceObserver(context.Background(), obs), GroundingJudgeInput{
		UserPrompt: "What is 2+2? One word.",
		Response:   "Two.",
		GuardName:  "draft_answer",
	})

	details := judgeConsultationDetails(t, obs)
	assert.Equal(t, RejectionQuality, details["rejection_class"],
		"the class the loop acts on must be in the trail, or its failure is undiagnosable")
}
