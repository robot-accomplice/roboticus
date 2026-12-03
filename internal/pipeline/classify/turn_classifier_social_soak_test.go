//go:build soak

package classify

import (
	"context"
	"sort"
	"testing"
	"time"
)

// Held-out phatic turns phrased as requests ("greet me", "say hi"): the KOP-217
// class. They are imperative in form, so the action and scheduling centroids can
// pull them, but they carry no information or action obligation.
var turnSocialRequestHeldOut = []string{
	"Greet me briefly.",
	"say hi to me",
	"just say good morning back",
	"wish me luck for today",
	"give me a quick hello",
	"tell me something nice",
}

// TestTurnSocialCalibrationSoak calibrates TurnIntentSocialThreshold on the bundled
// embedder. The social head must clear every phatic turn (the plain social set and
// the request-shaped KOP-217 set) and stay below every action, question and
// scheduler turn, because a social lean takes tools and obligations off the turn.
func TestTurnSocialCalibrationSoak(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	tc := NewTurnClassifier(sidecarEmbeddingClient(t, ctx))

	margins := func(turns []string) []float64 {
		out := make([]float64, 0, len(turns))
		for _, s := range turns {
			m := tc.Classify(ctx, s).IntentSocialMargin
			t.Logf("  %+.4f  %q", m, s)
			out = append(out, m)
		}
		sort.Float64s(out)
		return out
	}
	t.Log("SOCIAL set:")
	social := margins(append(append([]string{}, turnIntentSocialHeldOut...), turnSocialRequestHeldOut...))
	t.Log("COMPETITOR set:")
	var competitors []string
	competitors = append(competitors, turnIntentActionHeldOut...)
	competitors = append(competitors, turnIntentQuestionHeldOut...)
	competitors = append(competitors, turnSchedulingHeldOut...)
	others := margins(competitors)

	socialMin, otherMax := social[0], others[len(others)-1]
	t.Logf("SEPARATION social.min=%+.4f competitors.max=%+.4f gap-mid=%+.4f", socialMin, otherMax, (socialMin+otherMax)/2)
	for _, m := range social {
		if m <= TurnIntentSocialThreshold {
			t.Errorf("held-out social turn not above TurnIntentSocialThreshold (%.4f <= %.4f)", m, TurnIntentSocialThreshold)
		}
	}
	for _, m := range others {
		if m > TurnIntentSocialThreshold {
			t.Errorf("held-out non-social turn crossed TurnIntentSocialThreshold (%.4f > %.4f): it would lose its tools", m, TurnIntentSocialThreshold)
		}
	}
}
