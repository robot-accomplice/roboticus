package llm

import "testing"

func TestScoreExerciseResponse_EmptyCodeFenceFails(t *testing.T) {
	prompts := ExerciseMatrix
	if len(prompts) == 0 {
		t.Fatal("expected default exercise prompts")
	}
	for _, p := range prompts {
		for _, emptyFence := range []string{"```json\n```", "```\n```", "```"} {
			score, _, reasons := ScoreExerciseResponseWithReasons(p, emptyFence, ResponseEvidence{LedgerConsulted: true})
			if score != 0.0 {
				t.Fatalf("row %s/%s with %q scored %.2f (reasons=%v), want 0.0 FAIL",
					p.Intent, p.Complexity, emptyFence, score, reasons)
			}
		}
	}
}
