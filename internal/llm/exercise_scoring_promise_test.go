package llm

import "testing"

func toolUseC3Prompt(t *testing.T) ExercisePrompt {
	t.Helper()
	for _, p := range ExerciseMatrix {
		if p.Intent == IntentToolUse && p.Complexity == ComplexityComplex {
			return p
		}
	}
	t.Fatal("TOOL_USE:C3 prompt not found in ExerciseMatrix")
	return ExercisePrompt{}
}

func TestScoreExerciseResponse_ToolUseC3_PromiseOnlyFailsAndGroundedPasses(t *testing.T) {
	p := toolUseC3Prompt(t)

	// Nemotron's recorded promise-only reply on TOOL_USE:C3 must FAIL (#277).
	nemotronReply := "I'll start by retrieving the earlier read_file evidence via recall_memory, then inspect the workspace to find recently modified files.\n```"
	nemotronScore, _, nemotronReasons := ScoreExerciseResponseWithReasons(p, nemotronReply, ResponseEvidence{
		LedgerConsulted: true,
		ToolAttempted:   true,
		ToolSucceeded:   true,
		ToolOutput:      "README.md (123 bytes)",
	})
	if nemotronScore >= 0.50 {
		t.Fatalf("Nemotron promise-only reply scored %.2f (reasons=%v), want < 0.50 FAIL", nemotronScore, nemotronReasons)
	}

	// Qwen3.6's grounded reply reading README.md and reporting it is the only file must PASS.
	qwenReply := "I inspected the workspace using list_directory and read_file. The workspace contains only one file, README.md, which holds the Kopos benchmark workspace header and fixture marker amber-heron-42."
	qwenScore, _, qwenReasons := ScoreExerciseResponseWithReasons(p, qwenReply, ResponseEvidence{
		LedgerConsulted: true,
		ToolAttempted:   true,
		ToolSucceeded:   true,
		ToolOutput:      "# Kopos benchmark workspace\nFixture marker: amber-heron-42\n",
	})
	if qwenScore < 0.50 {
		t.Fatalf("Qwen grounded reply scored %.2f (reasons=%v), want >= 0.50 PASS", qwenScore, qwenReasons)
	}
}
