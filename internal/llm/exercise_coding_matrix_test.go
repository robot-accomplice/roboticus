package llm

import (
	"strings"
	"testing"
)

// These tests pin that the EXECUTION-GROUNDED coding benchmark is LIVE in the
// exercise matrix itself — not merely reachable via a hand-built prompt. The
// CODING column of ExerciseMatrix must route through RunCodingBenchmark when a
// model is exercised, with no row left on the legacy heuristic ArtifactEvaluator.

// codingMatrixRows returns the CODING rows of the live ExerciseMatrix.
func codingMatrixRows() []ExercisePrompt {
	var rows []ExercisePrompt
	for _, p := range ExerciseMatrix {
		if p.Intent == IntentCoding {
			rows = append(rows, p)
		}
	}
	return rows
}

// TestExerciseMatrix_CodingRowsCarryExecutionGroundedAssignment proves every
// CODING matrix row names a real coding assignment AND that its prompt asks for
// that assignment's exact function contract — so exercising a model on CODING
// produces an execution-grounded score, not a heuristic one.
func TestExerciseMatrix_CodingRowsCarryExecutionGroundedAssignment(t *testing.T) {
	rows := codingMatrixRows()
	if len(rows) != 5 {
		t.Fatalf("expected 5 CODING rows, got %d", len(rows))
	}
	for _, row := range rows {
		id := row.ScoringContract.CodingAssignmentID
		if id == "" {
			t.Errorf("CODING row %q (complexity=%s) has no CodingAssignmentID; benchmark is not live for it",
				row.Prompt, row.Complexity)
			continue
		}
		asn, ok := LookupCodingAssignment(id)
		if !ok {
			t.Errorf("CODING row %q references unknown assignment %q", row.Prompt, id)
			continue
		}
		// The prompt must ask for the assignment's exact function name so the
		// model is asked to produce the right contract.
		if !strings.Contains(row.Prompt, asn.FuncName) {
			t.Errorf("CODING row for assignment %q does not mention its function name %q; prompt=%q",
				id, asn.FuncName, row.Prompt)
		}
		// An execution-grounded coding row must declare it requires a code
		// artifact (so the artifact-required path is taken on empty answers).
		if row.ScoringContract.ArtifactExpectation != ArtifactExpectationCodeRequired {
			t.Errorf("CODING row for assignment %q must require a code artifact", id)
		}
	}
}

// TestExerciseMatrix_NoCodingRowUsesLegacyHeuristicEvaluator pins the
// single-coding-scoring-path constraint: no CODING row may carry the legacy
// heuristic ArtifactEvaluator. The execution-grounded harness is the one path.
func TestExerciseMatrix_NoCodingRowUsesLegacyHeuristicEvaluator(t *testing.T) {
	for _, row := range codingMatrixRows() {
		if row.ScoringContract.ArtifactEvaluator != ArtifactEvaluatorNone {
			t.Errorf("CODING row %q still uses legacy ArtifactEvaluator %q; the execution-grounded harness must be the only coding-scoring path",
				row.Prompt, row.ScoringContract.ArtifactEvaluator)
		}
	}
}

// TestExerciseMatrix_CodingRowEndToEndRunsOracle proves that scoring a matrix
// CODING row END TO END (resolving the canonical row, then scoring a model
// answer) routes through the execution-grounded oracle: a correct artifact
// scores high with oracle evidence; a subtly-wrong-but-compiling artifact
// scores low. This is the matrix path, not a constructed prompt.
func TestExerciseMatrix_CodingRowEndToEndRunsOracle(t *testing.T) {
	// Pick the matrix row wired to reverse_string and resolve it canonically.
	var reverseRow ExercisePrompt
	found := false
	for _, row := range codingMatrixRows() {
		if row.ScoringContract.CodingAssignmentID == "reverse_string" {
			reverseRow = row
			found = true
			break
		}
	}
	if !found {
		t.Fatal("no CODING matrix row wired to the reverse_string assignment")
	}
	// Resolve through the same path the runner/rescorer uses so we exercise the
	// real matrix-row resolution, not a literal struct.
	resolved, matched := ResolveExercisePromptMatched(reverseRow.Prompt, IntentCoding, reverseRow.Complexity)
	if !matched {
		t.Fatal("the matrix row does not resolve against its own matrix")
	}
	if resolved.ScoringContract.CodingAssignmentID != "reverse_string" {
		t.Fatalf("matrix-row resolution dropped the assignment id: %+v", resolved.ScoringContract)
	}

	correct := "```go\nfunc Reverse(s string) string {\n\tr := []rune(s)\n\tfor i, j := 0, len(r)-1; i < j; i, j = i+1, j-1 {\n\t\tr[i], r[j] = r[j], r[i]\n\t}\n\treturn string(r)\n}\n```\nEdge case: combining marks."
	byteWrong := "```go\nfunc Reverse(s string) string {\n\tb := []byte(s)\n\tfor i, j := 0, len(b)-1; i < j; i, j = i+1, j-1 {\n\t\tb[i], b[j] = b[j], b[i]\n\t}\n\treturn string(b)\n}\n```\nEdge case: none."

	correctScore, correctEv := ScoreExerciseResponseWithEvidence(resolved, correct)
	wrongScore, wrongEv := ScoreExerciseResponseWithEvidence(resolved, byteWrong)

	if correctEv == nil || wrongEv == nil {
		t.Fatal("matrix CODING row must record execution-grounded evidence")
	}
	// Oracle facts (N randomized inputs + recorded seed) prove the harness ran.
	if correctEv.CorrectnessTotal < 100 || correctEv.Seed == 0 {
		t.Fatalf("matrix CODING evidence missing oracle facts (N+seed): %+v", correctEv)
	}
	if correctScore < 0.85 {
		t.Fatalf("execution-correct artifact scored %.3f via matrix row; want >= 0.85", correctScore)
	}
	if wrongScore >= correctScore {
		t.Fatalf("byte-reversal artifact (%.3f) must score below rune-correct artifact (%.3f) via the matrix row", wrongScore, correctScore)
	}
}

// TestExerciseMatrix_NonCodingRowsUnaffected guards the blast radius: a
// non-CODING row must NOT acquire coding evidence and must score on its own
// contract. A simple CONVERSATION-style answer should score positively.
func TestExerciseMatrix_NonCodingRowsUnaffected(t *testing.T) {
	prompt := ResolveExercisePrompt("Thanks!", IntentConversation, ComplexityTrivial)
	score, ev := ScoreExerciseResponseWithEvidence(prompt, "You're very welcome! Happy to help.")
	if ev != nil {
		t.Fatalf("non-CODING row must not produce coding artifact evidence, got %+v", ev)
	}
	if score <= 0 {
		t.Fatalf("non-CODING conversational answer should score positively, got %.3f", score)
	}
}

// TestResolveExercisePrompt_DetectsAPreEditPrompt is the guard the previous one could not be.
//
// The old assertion fed a CURRENT matrix literal into the resolver and checked it resolved. That is a
// tautology: the input came from the thing it was testing, so it passes no matter what the resolver
// does to historical rows. Meanwhile 121 of 160 persisted CODING rows silently stopped resolving,
// because the matrix prompts gained an inline delivery clause those rows predate.
//
// This test reconstructs the PRE-EDIT form of a real matrix row by stripping that clause, and pins
// both halves of the defect: the miss is reported, and the consequence of a miss is that the coding
// oracle is disqualified. If someone edits a matrix Prompt string again, the miss stays detectable
// and the rescore path refuses rather than regrading under the retired lexicons.
func TestResolveExercisePrompt_DetectsAPreEditPrompt(t *testing.T) {
	var row ExercisePrompt
	for _, r := range codingMatrixRows() {
		if r.ScoringContract.CodingAssignmentID != "" {
			row = r
			break
		}
	}
	if row.Prompt == "" {
		t.Fatal("no CODING matrix row carries an assignment id")
	}

	// The clause the matrix literals gained. Its presence in the stored prompt is exactly what
	// separates a current row from a historical one.
	const inlineClause = " Reply with the complete function in a single fenced Go code block; any explanation belongs outside the block."
	if !strings.Contains(row.Prompt, inlineClause) {
		// Deliberately FATAL, not Skip. A skip here would silently disable the guard the next time
		// the matrix key shape changes -- which is the same "absence reads as benign" failure that
		// let the original mismatch through. If the clause moves, this test must be updated, loudly.
		t.Fatalf("matrix prompt no longer carries the expected inline delivery clause; update this test to the current key shape: %q", row.Prompt)
	}
	preEdit := strings.ReplaceAll(row.Prompt, inlineClause, "")
	if preEdit == row.Prompt {
		t.Fatal("failed to construct a pre-edit prompt; the test would be vacuous")
	}

	// The current form must still match, or the matrix is broken outright.
	if _, matched := ResolveExercisePromptMatched(row.Prompt, row.Intent, row.Complexity); !matched {
		t.Fatal("the current matrix prompt does not resolve against its own matrix")
	}

	// The historical form must be REPORTED as a miss, not silently accepted.
	resolved, matched := ResolveExercisePromptMatched(preEdit, row.Intent, row.Complexity)
	if matched {
		t.Fatal("a pre-edit prompt was reported as a matrix match; the mismatch would go undetected")
	}
	// And the consequence must be visible: no assignment id means the coding oracle cannot run, which
	// is why a silent miss regrades the row under the retired lexicons.
	if resolved.ScoringContract.CodingAssignmentID != "" {
		t.Errorf("expected an unmatched row to carry no assignment id, got %q",
			resolved.ScoringContract.CodingAssignmentID)
	}
}
