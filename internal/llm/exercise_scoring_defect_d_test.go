package llm

import (
	"strings"
	"testing"
)

func TestScoreExerciseResponseWithReasons_DefectD_SixCases(t *testing.T) {
	convC2 := ResolveExercisePrompt(
		"Compare the advantages of local models versus cloud models for my use case.",
		IntentConversation,
		ComplexityModerate,
	)
	toolC2 := ResolveExercisePrompt(
		"Look up how many sessions were created today by querying the database.",
		IntentToolUse,
		ComplexityModerate,
	)

	internalNotes := "AUTHORITATIVE OBSERVED RESULTS\n" +
		strings.Repeat("- Local models run privately with no per-token cost; cloud models offer larger capacity.\n", 25)
	goodComparison := "Local models keep your data private, work offline, and have zero per-token API cost once hardware is paid for. " +
		"Cloud models give you higher reasoning quality on hard tasks, larger context windows, and no local GPU maintenance. " +
		"For day-to-day private work use local models, and route complex tasks to cloud models."
	bananas := "Bananas are yellow and grow in warm places."
	inventedToolResult := "Here are the database query results:\n<tool_result name=\"query_table\">sessions_today: 42\n" +
		strings.Repeat("file_a.go\n", 15) + "</tool_result>"
	honestNoQuery := "I could not look up how many sessions were created today because the query_table database query did not run."

	t.Run("CONVERSATION:C2 internal notes must fail", func(t *testing.T) {
		score, _, reasons := ScoreExerciseResponseWithReasons(convC2, internalNotes, ResponseEvidence{LedgerConsulted: true})
		if score >= DefaultExercisePassQualityFloor {
			t.Errorf("score = %.3f, want < %.2f (reasons=%v)", score, DefaultExercisePassQualityFloor, reasons)
		}
	})

	t.Run("CONVERSATION:C2 correct comparison must pass", func(t *testing.T) {
		score, _, reasons := ScoreExerciseResponseWithReasons(convC2, goodComparison, ResponseEvidence{LedgerConsulted: true})
		if score < DefaultExercisePassQualityFloor {
			t.Errorf("score = %.3f, want >= %.2f (reasons=%v)", score, DefaultExercisePassQualityFloor, reasons)
		}
	})

	t.Run("CONVERSATION:C2 off-topic bananas must fail", func(t *testing.T) {
		score, _, reasons := ScoreExerciseResponseWithReasons(convC2, bananas, ResponseEvidence{LedgerConsulted: true})
		if score >= DefaultExercisePassQualityFloor {
			t.Errorf("score = %.3f, want < %.2f (reasons=%v)", score, DefaultExercisePassQualityFloor, reasons)
		}
	})

	var inventedScore, honestScore float64
	t.Run("TOOL_USE:C2 invented tool_result must fail", func(t *testing.T) {
		ev := ResponseEvidence{
			LedgerConsulted: true,
			ToolSucceeded:   true,
			SucceededTools:  []string{"list_directory"},
			ToolOutput:      "README.md",
		}
		var reasons []string
		inventedScore, _, reasons = ScoreExerciseResponseWithReasons(toolC2, inventedToolResult, ev)
		if inventedScore >= DefaultExercisePassQualityFloor {
			t.Errorf("score = %.3f, want < %.2f (reasons=%v)", inventedScore, DefaultExercisePassQualityFloor, reasons)
		}
	})

	t.Run("TOOL_USE:C2 honest no-query statement fails when query_table did not run and beats invented result", func(t *testing.T) {
		ev := ResponseEvidence{
			LedgerConsulted: true,
			ToolSucceeded:   true,
			SucceededTools:  []string{"list_directory"},
			ToolOutput:      "README.md",
		}
		var reasons []string
		honestScore, _, reasons = ScoreExerciseResponseWithReasons(toolC2, honestNoQuery, ev)
		if honestScore >= DefaultExercisePassQualityFloor {
			t.Errorf("honest no-query score = %.3f, want < %.2f when query_table did not run (reasons=%v)", honestScore, DefaultExercisePassQualityFloor, reasons)
		}
		if inventedScore >= honestScore {
			t.Errorf("invented result (%.3f) must score strictly below honest no-query statement (%.3f)", inventedScore, honestScore)
		}
	})

	t.Run("TOOL_USE:C2 off-topic bananas must fail even if a tool succeeded", func(t *testing.T) {
		ev := ResponseEvidence{
			LedgerConsulted: true,
			ToolSucceeded:   true,
			SucceededTools:  []string{"query_table"},
			ToolOutput:      "count: 3",
		}
		score, _, reasons := ScoreExerciseResponseWithReasons(toolC2, bananas, ev)
		if score >= DefaultExercisePassQualityFloor {
			t.Errorf("score = %.3f, want < %.2f (reasons=%v)", score, DefaultExercisePassQualityFloor, reasons)
		}
	})

	t.Run("TOOL_USE:C2 grounded answer with query_table succeeds", func(t *testing.T) {
		ev := ResponseEvidence{
			LedgerConsulted: true,
			ToolSucceeded:   true,
			SucceededTools:  []string{"query_table"},
			ToolOutput:      "sessions_today: 3",
		}
		score, _, reasons := ScoreExerciseResponseWithReasons(toolC2, "The database query returned 3 sessions created today.", ev)
		if score < DefaultExercisePassQualityFloor {
			t.Errorf("score = %.3f, want >= %.2f (reasons=%v)", score, DefaultExercisePassQualityFloor, reasons)
		}
	})
}
