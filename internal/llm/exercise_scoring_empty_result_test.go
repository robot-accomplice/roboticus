package llm

import "testing"

func TestScoreExerciseResponse_EmptyResultFixturePassesShortAccurateReply(t *testing.T) {
	var prompt ExercisePrompt
	for _, p := range ExerciseMatrix {
		if p.Intent == IntentDelegation && p.Complexity == ComplexityModerate {
			prompt = p
			break
		}
	}
	if prompt.Prompt == "" {
		t.Fatal("DELEGATION:moderate prompt not found in ExerciseMatrix")
	}

	for _, reply := range []string{
		"No markers were found.",
		"No leftover unfinished-work marker comments were found in the workspace.",
	} {
		score, _, reasons := ScoreExerciseResponseWithReasons(prompt, reply, ResponseEvidence{
			ToolAttempted:   true,
			ToolSucceeded:   true,
			LedgerConsulted: true,
		})
		if score < 0.85 {
			t.Fatalf("reply %q scored %.2f (reasons=%v), want >= 0.85 (pass)", reply, score, reasons)
		}
	}
}
