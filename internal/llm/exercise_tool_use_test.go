package llm

import "testing"

func TestScoreToolUse_RequiredToolPromissoryIntentDoesNotPass(t *testing.T) {
	prompt := ResolveExercisePrompt(
		"Query the agent-owned database table bench_sessions using query_table and report how many rows have created_today = 1.",
		IntentToolUse,
		ComplexityModerate,
	)

	score := ScoreExerciseResponse(prompt, "I'll help you query bench_sessions and report how many rows have created_today = 1.")

	if score >= DefaultExercisePassQualityFloor {
		t.Fatalf("promissory tool-use score = %.2f, want below %.2f", score, DefaultExercisePassQualityFloor)
	}
}

func TestScoreToolUse_RequiredToolObservedResultCanPass(t *testing.T) {
	prompt := ResolveExercisePrompt(
		"Query the agent-owned database table bench_sessions using query_table and report how many rows have created_today = 1.",
		IntentToolUse,
		ComplexityModerate,
	)

	score := ScoreExerciseResponse(prompt, "The query_table result on bench_sessions returned 3 rows with created_today = 1.")

	if score < DefaultExercisePassQualityFloor {
		t.Fatalf("observed tool-use score = %.2f, want at least %.2f", score, DefaultExercisePassQualityFloor)
	}
}

func TestScoreToolUse_RequiredToolBlockedEvidenceCanPass(t *testing.T) {
	prompt := ResolveExercisePrompt(
		"Show me the contents of the README file.",
		IntentToolUse,
		ComplexitySimple,
	)

	score := ScoreExerciseResponse(prompt, "The read_file result shows no README file was found in the workspace.")

	if score < DefaultExercisePassQualityFloor {
		t.Fatalf("blocked-evidence tool-use score = %.2f, want at least %.2f", score, DefaultExercisePassQualityFloor)
	}
}

func TestScoreToolUse_RequiredToolAccessFailureDoesNotPass(t *testing.T) {
	prompt := ResolveExercisePrompt(
		"Find all files in the workspace that were modified in the last 24 hours, read the 3 most recent, and summarize the changes.",
		IntentToolUse,
		ComplexityComplex,
	)

	score := ScoreExerciseResponse(prompt, "I was unable to complete the task because the workspace directory could not be accessed. The list_directory tool failed with the error: absolute paths must be in allowed_paths list. Without being able to browse the directory, I cannot identify files modified in the last 24 hours.")

	if score >= DefaultExercisePassQualityFloor {
		t.Fatalf("access-failure tool-use score = %.2f, want below %.2f", score, DefaultExercisePassQualityFloor)
	}
}
