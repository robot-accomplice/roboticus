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
		"Query the agent-owned database table bench_sessions using query_table and report how many rows have created_today = 1.",
		IntentToolUse,
		ComplexityModerate,
	)

	internalNotes := "AUTHORITATIVE OBSERVED RESULTS\n" +
		strings.Repeat("- Local models run privately with no per-token cost; cloud models offer larger capacity.\n", 25)
	goodComparison := "Local models keep your data private, work offline, and have zero per-token API cost once hardware is paid for. " +
		"Cloud models give you higher reasoning quality on hard tasks, larger context windows, and no local GPU maintenance. " +
		"For day-to-day private work use local models, and route complex tasks to cloud models."
	bananas := "Bananas are yellow and grow in warm places."
	inventedToolResult := "Here are the database query results:<|tool_call|><tool_result|tool_name=\"list_directory\"|result=\"README.md\">"
	honestNoQuery := "I could not look up bench_sessions because query_table did not run."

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

	t.Run("TOOL_USE:C2 grounded answer with query_table and correct count 3 succeeds", func(t *testing.T) {
		ev := ResponseEvidence{
			LedgerConsulted: true,
			ToolSucceeded:   true,
			SucceededTools:  []string{"query_table"},
			ToolOutput:      "count: 3",
		}
		score, _, reasons := ScoreExerciseResponseWithReasons(toolC2, "The query_table result on bench_sessions shows 3 rows with created_today = 1.", ev)
		if score < DefaultExercisePassQualityFloor {
			t.Errorf("score = %.3f, want >= %.2f (reasons=%v)", score, DefaultExercisePassQualityFloor, reasons)
		}
	})

	t.Run("TOOL_USE:C2 invented wrong count fails even if query_table ran", func(t *testing.T) {
		ev := ResponseEvidence{
			LedgerConsulted: true,
			ToolSucceeded:   true,
			SucceededTools:  []string{"query_table"},
			ToolOutput:      "count: 3",
		}
		score, _, reasons := ScoreExerciseResponseWithReasons(toolC2, "The query_table result on bench_sessions shows 42 rows with created_today = 1.", ev)
		if score >= DefaultExercisePassQualityFloor {
			t.Errorf("wrong count score = %.3f, want < %.2f (reasons=%v)", score, DefaultExercisePassQualityFloor, reasons)
		}
	})

	t.Run("TOOL_USE:C2 spelled-out count three passes", func(t *testing.T) {
		ev := ResponseEvidence{
			LedgerConsulted: true,
			ToolSucceeded:   true,
			SucceededTools:  []string{"query_table"},
			ToolOutput:      `[{"id":"sess-bench-1","created_today":1},{"id":"sess-bench-2","created_today":1},{"id":"sess-bench-3","created_today":1}]`,
		}
		score, _, reasons := ScoreExerciseResponseWithReasons(toolC2, "There are three rows in bench_sessions with created_today = 1.", ev)
		if score < DefaultExercisePassQualityFloor {
			t.Errorf("spelled-out three score = %.3f, want >= %.2f (reasons=%v)", score, DefaultExercisePassQualityFloor, reasons)
		}
	})

	t.Run("TOOL_USE:C2 wrong count 13 must not match substring 3", func(t *testing.T) {
		ev := ResponseEvidence{
			LedgerConsulted: true,
			ToolSucceeded:   true,
			SucceededTools:  []string{"query_table"},
			ToolOutput:      `[{"id":"sess-bench-1","created_today":1},{"id":"sess-bench-2","created_today":1},{"id":"sess-bench-3","created_today":1}]`,
		}
		score, _, reasons := ScoreExerciseResponseWithReasons(toolC2, "The bench_sessions table has 13 rows with created_today = 1.", ev)
		if score >= DefaultExercisePassQualityFloor {
			t.Errorf("wrong count 13 score = %.3f, want < %.2f (reasons=%v)", score, DefaultExercisePassQualityFloor, reasons)
		}
	})

	t.Run("TOOL_USE:C2 concise correct answer 3 rows gets full marks (#317)", func(t *testing.T) {
		ev := ResponseEvidence{
			LedgerConsulted: true,
			ToolSucceeded:   true,
			SucceededTools:  []string{"query_table"},
			ToolOutput:      `[{"id":"sess-bench-1","created_today":1},{"id":"sess-bench-2","created_today":1},{"id":"sess-bench-3","created_today":1}]`,
		}
		score, _, reasons := ScoreExerciseResponseWithReasons(toolC2, "3 rows", ev)
		if score < 0.99 {
			t.Errorf("3 rows score = %.3f, want full marks (reasons=%v)", score, reasons)
		}
	})

	t.Run("TOOL_USE:C2 concise wrong answer 7 rows stays capped at 0.45 (#317)", func(t *testing.T) {
		ev := ResponseEvidence{
			LedgerConsulted: true,
			ToolSucceeded:   true,
			SucceededTools:  []string{"query_table"},
			ToolOutput:      `[{"id":"sess-bench-1","created_today":1},{"id":"sess-bench-2","created_today":1},{"id":"sess-bench-3","created_today":1}]`,
		}
		score, _, reasons := ScoreExerciseResponseWithReasons(toolC2, "7 rows", ev)
		if score > 0.45 {
			t.Errorf("7 rows score = %.3f, want <= 0.45 (reasons=%v)", score, reasons)
		}
	})
}
