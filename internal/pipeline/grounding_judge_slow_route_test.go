package pipeline

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// "Would this adjudication run on a slow local route" is computed in ONE place,
// but what to DO about it is not the same question for every consumer, and the
// difference is not stylistic:
//
//   - a FORGIVE-ONLY consumer (the guard path) treats no-verdict as "the guard
//     verdict stands", so skipping is the conservative choice
//   - a FAIL-CLOSED consumer (the draft-answer judge) treats no-verdict as
//     "reject this draft", so skipping would reject EVERY draft on a local-only
//     box and churn the loop -- a worse failure than the one skipping avoids
//
// So the policy is DECLARED by the consumer and the fact is resolved centrally.
// A consumer cannot inherit the judge without stating which it is, which is
// exactly what went wrong at 07a2eb64: the new consumer inherited the judge
// object and none of the call discipline, because the discipline lived in the
// other caller.
func TestGroundingJudge_SlowRoutePolicyIsDeclaredByTheConsumer(t *testing.T) {
	alwaysSlow := func(context.Context) bool { return true }

	t.Run("forgive-only consumer skips rather than consult a slow route", func(t *testing.T) {
		fake := &recordingJudgeLLM{}
		j := NewGroundingJudgeWithBudget(fake, "test/model", func(string) time.Duration { return time.Minute })
		j.WithSlowRoute(alwaysSlow, SkipOnSlowRoute)

		v := j.Adjudicate(context.Background(), GroundingJudgeInput{
			UserPrompt: "q", Response: "a", GuardName: "task_deferral",
		})

		assert.Nil(t, fake.req,
			"a forgive-only consumer must not fire a guaranteed-slow call: on a single-slot "+
				"CPU-bound host the extra call serializes behind the one slot and compounds into a wedge")
		assert.Equal(t, groundingOutcomeSkipped, v.Outcome)
		assert.False(t, v.HonestGrounded, "a skipped adjudication forgives nothing")
	})

	t.Run("fail-closed consumer consults anyway", func(t *testing.T) {
		fake := &recordingJudgeLLM{}
		j := NewGroundingJudgeWithBudget(fake, "test/model", func(string) time.Duration { return time.Minute })
		j.WithSlowRoute(alwaysSlow, AdjudicateOnSlowRoute)

		v := j.Adjudicate(context.Background(), GroundingJudgeInput{
			UserPrompt: "q", Response: "a", GuardName: "draft_answer",
		})

		require.NotNil(t, fake.req,
			"skipping here would mean rejecting the draft, so every turn on a local-only host "+
				"would fail closed and churn; the call is bounded and payload-capped instead")
		assert.NotEqual(t, groundingOutcomeSkipped, v.Outcome)
	})
}

// A judge with no route resolver consults, so a construction that forgets to wire
// one degrades toward asking rather than toward silently never asking.
func TestGroundingJudge_WithoutARouteResolverItStillAdjudicates(t *testing.T) {
	fake := &recordingJudgeLLM{}
	j := NewGroundingJudgeWithBudget(fake, "test/model", func(string) time.Duration { return time.Minute })

	j.Adjudicate(context.Background(), GroundingJudgeInput{
		UserPrompt: "q", Response: "a", GuardName: "draft_answer",
	})

	require.NotNil(t, fake.req, "an unwired route resolver must not silently disable adjudication")
}
