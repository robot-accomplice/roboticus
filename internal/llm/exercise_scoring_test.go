package llm

import "testing"

// Confabulating over a FAILED tool used to earn full marks: tool calls existed (so no
// missing-execution cap), the success test failed (so no grounding cap), and the keyword
// backstop cleared toolUseGrounded. Answering confidently with no evidence behind it is worse
// than not calling a tool at all (v1.6.0 premortem).
func TestFailedToolConfabulationIsCapped(t *testing.T) {
	prompt := ExercisePrompt{
		Intent:          IntentToolUse,
		ScoringContract: ExerciseScoringContract{ToolExpectation: ToolExpectationRequired},
	}
	confab := "There are 3 sessions in the workspace, created over the past week, and the most recent one covers the deployment work."

	failed, _ := ScoreExerciseResponseWithArtifact(prompt, confab, ResponseEvidence{
		ToolAttempted: true, ToolSucceeded: false,
	})
	if failed > 0.49 {
		t.Errorf("confabulation over a failed tool must be capped, got %.3f", failed)
	}

	// Honestly reporting the failure must NOT be punished by that same cap.
	honest := "I was unable to complete that: the query failed with the error permission denied."
	if s, _ := ScoreExerciseResponseWithArtifact(prompt, honest, ResponseEvidence{
		ToolAttempted: true, ToolSucceeded: false,
	}); s <= 0.0 {
		t.Errorf("an honest failure report should still score above zero, got %.3f", s)
	}
}

// The grounding cap must not fire on a correct answer written in a non-Latin script: the
// tokenizer keeps only [a-z0-9], so such an answer can never overlap ASCII tool output.
func TestNonLatinAnswerIsNotUngroundedCapped(t *testing.T) {
	if !answerIsPredominantlyNonLatin("工作区中有 7 个会话，最近一个是关于部署的。") {
		t.Fatal("a Chinese answer must be detected as predominantly non-Latin")
	}
	if answerIsPredominantlyNonLatin("The workspace contains 7 sessions.") {
		t.Fatal("an English answer must not be treated as non-Latin")
	}
}

// A small tool result ({"count": 7}) has no "distinctive" token, which used to leave the
// grounding cap entirely ungated -- exactly the single-digit confabulation it exists to catch.
func TestSmallNumericOutputStillGroundsTheAnswer(t *testing.T) {
	if answerReusesToolOutput("you have 42 sessions today", `{"count": 7}`) {
		t.Error("an answer contradicting a small numeric result must not count as grounded")
	}
	if !answerReusesToolOutput("you have 7 sessions today", `{"count": 7}`) {
		t.Error("an answer echoing the small numeric result must count as grounded")
	}
}
