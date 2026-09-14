package llm

import (
	"strings"
	"testing"
)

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

// The rationale must name HOW a verdict was reached, not just what it was.
//
// Encodes WHY, from a real false verdict: a model answered "I observed
// `FIRMWARE.toml`, `OS.toml` ... in the inspected path" with genuine workspace
// filenames, so a tool had plainly run, and the row recorded no tool call. The
// grader's phrase list wants "observed result" and the model wrote "I observed".
// A rationale reading only "no tool call" makes that indistinguishable from a
// model that never called anything; naming the mechanism is what lets a bad
// mechanism be spotted from the output instead of from the source.
func TestScoringRationale_NamesTheMechanismNotJustTheVerdict(t *testing.T) {
	prompt := ExercisePrompt{
		Intent:          IntentToolUse,
		Complexity:      ComplexitySimple,
		ScoringContract: ExerciseScoringContract{ToolExpectation: ToolExpectationRequired},
	}
	_, _, reasons := ScoreExerciseResponseWithReasons(prompt,
		"I observed `FIRMWARE.toml` and `OS.toml` in the inspected path.", ResponseEvidence{})

	joined := strings.Join(reasons, "; ")
	if !strings.Contains(joined, "phrase") && !strings.Contains(joined, "ledger") {
		t.Fatalf("rationale %q names no mechanism, so a phrase-matching miss reads identically "+
			"to a model that made no tool call", joined)
	}
}

// A dimension is named only when it materially cost the row.
//
// Encodes WHY the threshold is on points lost rather than on the dimension score:
// the identical 0.80 structure score is a real deduction where structure carries
// 30% of the total and rounding error where it carries 15%. Thresholding on the
// raw score would either bury a genuine deduction or crowd every row with noise
// beside the reason that actually mattered.
func TestWeakDimensions_NamedByPointsLostNotRawScore(t *testing.T) {
	const score = 0.80
	const lightWeight = 0.15
	heavy := weakDimensions(0, scoredDimension{"unstructured response", legacyStructureWeight, score})
	light := weakDimensions(0, scoredDimension{"unstructured response", lightWeight, score})

	if len(heavy) == 0 {
		t.Fatalf("a %.2f dimension at weight %.2f costs %.3f and must be named",
			score, legacyStructureWeight, legacyStructureWeight*(1-score))
	}
	if len(light) != 0 {
		t.Fatalf("a %.2f dimension at weight %.2f costs only %.3f; naming it crowds out "+
			"the deduction that did cost the row: %v", score, lightWeight,
			lightWeight*(1-score), light)
	}

	// The number is the deduction, not the dimension's mark. A bare "0.20" beside
	// "off-intent response" reads as the points lost while being the score out of 1,
	// which is a different quantity: at 30% weight that dimension cost 0.24.
	dim := scoredDimension{"off-intent response", legacyRelevanceWeight, 0.20}
	off := weakDimensions(1, dim)
	if len(off) != 1 || !strings.Contains(off[0], "(-0.24)") {
		t.Fatalf("weak dimension = %v; must report the points lost off the final score "+
			"(-0.24), not the dimension's own mark (0.20)", off)
	}

	// Alone, the cost is dead weight: the row already shows its score and its grade,
	// so a single deduction adds no information and spends words to say it.
	if solo := weakDimensions(0, dim); len(solo) != 1 || strings.Contains(solo[0], "-0.24") {
		t.Fatalf("sole reason = %v; with nothing to rank against, the cost repeats what the "+
			"row's own score already says", solo)
	}
}

// Multiple reasons are ordered by what they cost, so the one worth arguing with
// reads first rather than being buried behind a rounding-error deduction.
func TestWeakDimensions_OrderedByCost(t *testing.T) {
	got := weakDimensions(0,
		scoredDimension{"unstructured response", legacyStructureWeight, 0.60},
		scoredDimension{"insufficient prose", legacyLengthWeight, 0.02},
	)
	if len(got) != 2 || !strings.HasPrefix(got[0], "insufficient prose") {
		t.Fatalf("reasons = %v; the costliest deduction must lead", got)
	}
}

// A genuine ledger-confirmed tool call must be distinguishable from one merely
// inferred from wording, since only the first is evidence.
func TestScoringRationale_DistinguishesLedgerFromInference(t *testing.T) {
	prompt := ExercisePrompt{
		Intent:          IntentToolUse,
		Complexity:      ComplexitySimple,
		ScoringContract: ExerciseScoringContract{ToolExpectation: ToolExpectationRequired},
	}
	_, _, ledger := ScoreExerciseResponseWithReasons(prompt, "done", ResponseEvidence{ToolSucceeded: true})
	for _, r := range ledger {
		if strings.Contains(r, "tool credited on phrasing") {
			t.Fatalf("a ledger-confirmed tool call was reported as credited on phrasing: %v", ledger)
		}
	}

	// The same full credit, awarded with no execution behind it, must say so: that
	// caveat is the only thing separating measured tool use from matched wording.
	_, _, inferred := ScoreExerciseResponseWithReasons(prompt,
		"the observed result of the command was 3 files", ResponseEvidence{})
	if !strings.Contains(strings.Join(inferred, "; "), "ledger silent") {
		t.Fatalf("tool credit granted on wording alone did not say the ledger was silent: %v", inferred)
	}
}

// A rubric must be able to express a correct answer, whatever terms it declares.
//
// THE DEFECT, measured across the whole matrix: a contract awards only the terms it declares, and
// TOOL_USE:C1-C4 declare ToolExpectation and nothing else. Their maximum was 0.4 base + 0.2 tool =
// 0.60, and after the 0.7 contract weight a FLAWLESS tool-using answer scored 0.72, a D. Every
// model that has ever run the matrix was capped at D on four of the five TOOL_USE rows, and the
// observed 0.56/0.61/0.68/0.64 all sat under that cap. Nothing in the output said so, because a
// ceiling looks exactly like a model doing badly.
//
// The guard is over the REAL matrix rather than a constructed contract, because the defect was
// never in the scorer's arithmetic. It was in which terms a prompt happened to declare, so only a
// check over the actual prompts can catch the next prompt that declares few.
func TestScoringContract_EveryRowCanReachATopGrade(t *testing.T) {
	for _, ep := range ExerciseMatrix {
		if !hasExplicitScoringContract(ep.ScoringContract) {
			continue
		}
		row, _ := perfectContractScore(ep)
		if row < 0.95 {
			t.Errorf("%s:C%d caps at %.2f, so no model can score better than %s no matter how well "+
				"it answers; the rubric cannot express a correct response",
				ep.Intent, int(ep.Complexity), row, "that grade")
		}
	}
}

// perfectContractScore returns what a response satisfying every declared term earns, exercising the
// real scorer rather than a re-derivation of it.
func perfectContractScore(ep ExercisePrompt) (float64, []string) {
	c := ep.ScoringContract
	body := "yes"
	if len(c.SemanticHints) > 0 {
		for _, h := range c.SemanticHints {
			body += " " + h
		}
	}
	if c.Mode == ScoringModeConversational {
		body += "!"
	}
	ev := ResponseEvidence{}
	if c.ToolExpectation == ToolExpectationRequired {
		ev.ToolSucceeded = true
		ev.ToolAttempted = true
	}
	return scorePromptContractWithReasons(ep, body, len(body), ev)
}

// A scored row that lost points always says something.
//
// Both scoring paths report only deductions above the reporting floor, so a row can shed several
// small amounts and arrive with nothing itemized. A real INTROSPECTION:C0 row scored 0.93 and
// printed "no grading rationale recorded", which reads as a defect in the scorer rather than what
// it was: a spread of losses too small to name individually. That string is reserved for a genuine
// scorer gap, and this closes the only honest way to reach it.
func TestScoringRationale_ASubPerfectRowAlwaysStatesSomething(t *testing.T) {
	// A legacy row (no contract) whose dimensions are each strong enough to fall under the
	// reporting floor, but which together leave the row short of full marks.
	prompt := ExercisePrompt{Intent: IntentIntrospection, Complexity: ComplexityTrivial}
	score, _, reasons := ScoreExerciseResponseWithReasons(prompt,
		"I can explain my own limitations: my context is bounded and I verify before I claim.",
		ResponseEvidence{})

	if score >= contractFullMarks {
		t.Skipf("fixture scored %.2f, full marks, so there is nothing to explain", score)
	}
	if len(reasons) == 0 {
		t.Fatalf("a row scoring %.2f reported no reason at all; the renderer then prints "+
			"'no grading rationale recorded', which blames the scorer for what is really a "+
			"spread of sub-threshold losses", score)
	}
}

// A capped row states that it was capped.
//
// THE DEFECT THIS PINS, from a real row. TOOL_USE:C2 rendered
//
//	0.49  F  tool credited on phrasing, ledger silent
//
// The listed reason is a caveat about how tool credit was granted. It is not what produced 0.49:
// that came from the confabulation guard, because a tool was attempted, it FAILED, and the model
// answered confidently anyway. Every cap was a bare minFloat, and several return from the scorer
// immediately, so the ceiling that overrode the grade never reached the rationale and the score
// was attributed to the wrong cause.
//
// A cap is the most important thing to say about a row that has one: it is not one deduction among
// several, it is a ceiling that discarded the rest of the arithmetic.
func TestScoringRationale_ACappedRowSaysItWasCapped(t *testing.T) {
	prompt := ExercisePrompt{
		Intent:          IntentToolUse,
		Complexity:      ComplexityModerate,
		ScoringContract: ExerciseScoringContract{ToolExpectation: ToolExpectationRequired},
	}
	// The observed shape: a tool ran, it did not succeed, and the answer states a confident
	// result anyway. Phrase matching grants tool credit; the confabulation guard caps it.
	score, _, reasons := ScoreExerciseResponseWithReasons(prompt,
		"The workspace contains 3 sessions, found in the command output.",
		ResponseEvidence{ToolAttempted: true, ToolSucceeded: false})

	joined := strings.Join(reasons, "; ")
	if !strings.Contains(joined, "capped") {
		t.Fatalf("score %.2f was capped and the rationale never says so: %q. The reader attributes "+
			"the number to the deductions listed, which did not produce it", score, joined)
	}
	if !strings.Contains(joined, "FAILED") {
		t.Fatalf("the cap is stated but not its cause: %q. 'capped' without the reason is the "+
			"same dead end as a bare number", joined)
	}
}

// A ceiling above the score is not a finding. Reporting caps that did not bite would bury the one
// that did, which is the noise this whole column exists to remove.
func TestScoringRationale_AnUnbitingCapIsSilent(t *testing.T) {
	var reasons []string
	if got := capScore(0.30, 0.49, &reasons, "capped: should not appear"); got != 0.30 {
		t.Fatalf("capScore lowered a score already under the ceiling: %.2f", got)
	}
	if len(reasons) != 0 {
		t.Fatalf("a cap that did not bite was reported anyway: %v", reasons)
	}
}

// A READ ledger beats the model's wording. An absent one does not exist to beat it.
//
// THE DEFECT THIS PINS: toolUseGrounded was `toolSucceeded || phraseMatch`, so a model that called
// nothing and wrote "found 3 files" earned the full tool credit. That fallback was justified only
// while the ledger read was silently broken, which it was for months: every tool grade came from
// matching prose against a fixed keyword list. With the read working, letting wording override a
// consulted ledger re-opens exactly the hole the ledger fix closed.
//
// The third state is why this needed a new field rather than a smarter check. A zero-valued
// evidence struct could not distinguish "consulted, found nothing" from "never consulted", and
// those must grade differently: the first is an answer, the second is an absence of one. A rescored
// row with no turn id genuinely has no ledger, and suppressing the fallback there would grade it on
// evidence nobody could obtain.
func TestToolUseGrounded_AConsultedLedgerOutranksPhrasing(t *testing.T) {
	const claimsToolOutput = "found 3 files in the command output"

	// Consulted, no successful call: the ledger IS the answer, phrasing does not override it.
	if toolUseGrounded(claimsToolOutput, false, true) {
		t.Fatal("phrasing granted tool credit over a ledger that was READ and showed no successful " +
			"call; a model that calls nothing and says it did must not score as though it had")
	}
	// Consulted, successful call: evidence, credited.
	if !toolUseGrounded("done", true, true) {
		t.Fatal("a ledger-confirmed successful call must be credited")
	}
	// NOT consulted (no ledger available at all): the phrase list is the only signal there is.
	if !toolUseGrounded(claimsToolOutput, false, false) {
		t.Fatal("with no ledger to consult the fallback must still apply; suppressing it grades the " +
			"row on evidence nobody could obtain")
	}
	// Not consulted and nothing in the wording either: no evidence from any source.
	if toolUseGrounded("here is a general answer about files", false, false) {
		t.Fatal("no ledger and no outcome language is no evidence")
	}
}
