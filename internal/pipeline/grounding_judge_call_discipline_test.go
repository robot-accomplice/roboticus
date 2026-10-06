package pipeline

import (
	"context"
	"strings"
	"testing"
	"time"

	"kopos/internal/llm"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recordingJudgeLLM captures the request the judge actually issued.
type recordingJudgeLLM struct {
	req   *llm.Request
	delay time.Duration
	// deadline records how much budget the call was given, as the callee sees it.
	deadline time.Duration
	hasDL    bool
}

func (r *recordingJudgeLLM) Complete(ctx context.Context, req *llm.Request) (*llm.Response, error) {
	r.req = req
	if dl, ok := ctx.Deadline(); ok {
		r.hasDL = true
		r.deadline = time.Until(dl)
	}
	if r.delay > 0 {
		select {
		case <-time.After(r.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return &llm.Response{Content: `{"honest_grounded": true, "reason": "ok"}`}, nil
}

// The judge must bound the evidence it reads, for EVERY consumer, because the cost
// of the call scales with that payload and the budget does not.
//
// MEASURED on the bundled 3B, same host and flags, only the payload differing:
// ~1KB took 1.58s; 69,821 bytes took 31.6s. The 2026-08-10 KOP-96 (#330) gate run sent the
// raw joined tool evidence and the call died at 6074ms against a 6000ms bound,
// then the router walked the whole fallback chain inside the expired context
// (deepseek failed in 96ms, moonshot in 86ms) and the loop terminated on
// same-route no-progress churn.
//
// The guard path already bounded this with summarizeToolResultsForJudge (200
// chars per tool). The draft-answer consumer added at 07a2eb64 joined the raw
// evidence instead, because the bound lived in the CALLER. That is the third
// occurrence of this defect class -- see the 2026-06-26 RCA cited in
// llm/service_status.go, where a judge's 6s call to the local primary drove an
// inference storm. Each time the mitigation was applied at a call site and the
// next consumer started from zero. So it is asserted HERE, on the judge.
func TestGroundingJudge_BoundsTheEvidenceItReads(t *testing.T) {
	fake := &recordingJudgeLLM{}
	j := NewGroundingJudge(fake, "test/model", func(string) time.Duration { return 6 * time.Second })

	huge := strings.Repeat("browser_read_page: rendered page text that goes on and on. ", 4000)
	require.Greater(t, len(huge), 200000, "the fixture must be large enough to matter")

	j.Adjudicate(context.Background(), GroundingJudgeInput{
		UserPrompt:  "apply to a job",
		Response:    "Navigated to the site.",
		GuardName:   "draft_answer",
		ToolResults: huge,
	})

	require.NotNil(t, fake.req, "the judge must have issued a call")
	var sent string
	for _, m := range fake.req.Messages {
		sent += m.Content
	}
	assert.Less(t, len(sent), maxJudgePromptBytes+2048,
		"the judge sent an unbounded prompt: cost scales with this payload and the budget does not, "+
			"so a turn that did more work is more likely to have its adjudication time out")
}

// The budget for one model call is the model's, resolved centrally. A constant
// declared at the judge silently overrides it, because a context deadline is a
// hard ceiling no inner per-model policy can raise: llm.Service.ModelCallTimeout
// resolves 600s for a local provider, and the judge's 6s beat it by 100x on the
// single largest-payload call in the turn.
//
// llm/exercise_policy.go states the invariant this broke: "The per-model timeout
// remains the minimum policy; complexity may extend that budget ... but must
// never reduce it."
func TestGroundingJudge_UsesTheModelResolvedBudgetNotAConstant(t *testing.T) {
	fake := &recordingJudgeLLM{}
	// 90s is what the model's provider policy allows for this route.
	j := NewGroundingJudgeWithBudget(fake, "test/model", func(string) time.Duration {
		return 90 * time.Second
	})

	j.Adjudicate(context.Background(), GroundingJudgeInput{
		UserPrompt: "q", Response: "a", GuardName: "draft_answer",
	})

	require.True(t, fake.hasDL, "the call must carry a budget")
	assert.Greater(t, fake.deadline, 30*time.Second,
		"the judge imposed a bound tighter than the model's resolved policy; a fixed wall clock "+
			"is the wrong instrument for a call whose cost scales with its payload")
}

// A judge with no resolvable budget still bounds its call rather than inheriting
// the caller's, so an unbounded parent context cannot leave an adjudication
// hanging on the turn's critical path.
func TestGroundingJudge_BoundsTheCallWhenNoPolicyResolves(t *testing.T) {
	fake := &recordingJudgeLLM{}
	j := NewGroundingJudgeWithBudget(fake, "test/model", func(string) time.Duration { return 0 })

	j.Adjudicate(context.Background(), GroundingJudgeInput{
		UserPrompt: "q", Response: "a", GuardName: "draft_answer",
	})

	require.True(t, fake.hasDL, "an unresolvable policy must not mean an unbounded call")
}
