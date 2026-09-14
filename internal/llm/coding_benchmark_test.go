package llm

import (
	"strings"
	"testing"
)

// These tests pin the EXECUTION-GROUNDED coding benchmark: every axis
// (compile / correctness / format+lint) is decided by RUNNING THE
// TOOLCHAIN or by comparing against an in-process reference oracle over
// RANDOMIZED inputs — never by an LLM-judge and never by model
// self-report. The headline test (TestCodingBenchmark_RandomizedOracleCatchesSubtlyWrong)
// proves the randomized oracle catches a defect that a handful of fixed
// cases would miss.

// codingBenchmarkSeed is the deterministic seed used across these tests so
// the randomized oracle is reproducible.
const codingBenchmarkTestSeed int64 = 0xC0DEF00D

func findStarterAssignment(t *testing.T, id string) CodingAssignment {
	t.Helper()
	for _, a := range CodingAssignments() {
		if a.ID == id {
			return a
		}
	}
	t.Fatalf("starter assignment %q not found; have %d assignments", id, len(CodingAssignments()))
	return CodingAssignment{}
}

// probeCodingArtifactFixedCases drives the model's function over a FIXED set
// of inputs through the same sandbox harness and returns the fraction matching
// the oracle. Used to prove a subtly-wrong artifact passes fixed ASCII cases
// (so the randomized contrast is real).
func probeCodingArtifactFixedCases(t *testing.T, asn CodingAssignment, content string, inputs []string) float64 {
	t.Helper()
	artifact := extractPrimaryCodeArtifact(content)
	src := normalizeGoArtifactSource(artifact.Code)
	fnSource, ok := extractNamedGoStringFunction(src, asn.FuncName)
	if !ok {
		t.Fatalf("probe: could not extract %q", asn.FuncName)
	}
	run := runArtifactOverInputs(asn.FuncName, fnSource, inputs)
	if !run.compiled {
		t.Fatalf("probe: artifact did not compile")
	}
	matched, total, _, _, _ := compareToOracle(asn, inputs, run.outputs)
	if total == 0 {
		return 0
	}
	return float64(matched) / float64(total)
}

// Test 1: a KNOWN-CORRECT reference artifact scores ~full correctness, and
// the seed makes it reproducible.
func TestCodingBenchmark_KnownCorrectArtifactScoresFull(t *testing.T) {
	asn := findStarterAssignment(t, "reverse_string")
	// The model's artifact: an independent-but-correct implementation of the
	// same contract (NOT literally the oracle source).
	artifact := "```go\nfunc Reverse(s string) string {\n\tr := []rune(s)\n\tout := make([]rune, len(r))\n\tfor i := range r {\n\t\tout[len(r)-1-i] = r[i]\n\t}\n\treturn string(out)\n}\n```"

	res := RunCodingBenchmark(asn, artifact, codingBenchmarkTestSeed)
	if !res.Evidence.Compiled {
		t.Fatalf("known-correct artifact failed to compile: %+v", res.Evidence)
	}
	if res.Evidence.CorrectnessFraction < 0.99 {
		t.Fatalf("known-correct artifact correctness=%.3f over N=%d (seed=%d), want >= 0.99; first fail in=%q got=%q want=%q",
			res.Evidence.CorrectnessFraction, res.Evidence.CorrectnessTotal, res.Evidence.Seed,
			res.Evidence.FirstFailingInput, res.Evidence.FirstFailingOutput, res.Evidence.FirstFailingExpected)
	}
	if res.Evidence.CorrectnessTotal < 100 {
		t.Fatalf("expected N>=100 randomized inputs, got %d", res.Evidence.CorrectnessTotal)
	}
	if res.Evidence.Seed != codingBenchmarkTestSeed {
		t.Fatalf("evidence must record the seed for reproducibility: got %d want %d", res.Evidence.Seed, codingBenchmarkTestSeed)
	}
	if res.Score < 0.9 {
		t.Fatalf("known-correct artifact score=%.3f, want >= 0.90 (evidence=%+v)", res.Score, res.Evidence)
	}

	// Reproducibility: same seed -> identical correctness fraction and N.
	res2 := RunCodingBenchmark(asn, artifact, codingBenchmarkTestSeed)
	if res2.Evidence.CorrectnessFraction != res.Evidence.CorrectnessFraction || res2.Evidence.CorrectnessTotal != res.Evidence.CorrectnessTotal {
		t.Fatalf("seed not reproducible: run1=(%.4f,%d) run2=(%.4f,%d)",
			res.Evidence.CorrectnessFraction, res.Evidence.CorrectnessTotal,
			res2.Evidence.CorrectnessFraction, res2.Evidence.CorrectnessTotal)
	}
}

// Test 2 (HEADLINE): a SUBTLY-WRONG artifact that passes a few fixed cases
// but fails on randomized inputs (here: wrong on multi-byte unicode because
// it reverses BYTES not runes) must score LOW correctness — proving the
// randomized property oracle catches what fixed ASCII cases miss.
func TestCodingBenchmark_RandomizedOracleCatchesSubtlyWrong(t *testing.T) {
	asn := findStarterAssignment(t, "reverse_string")
	// Byte-reversal: correct for pure ASCII ("ab"->"ba", "robot"->"tobor")
	// but corrupts any multi-byte rune. The randomized generator emits
	// unicode, so this is caught.
	subtlyWrong := "```go\nfunc Reverse(s string) string {\n\tb := []byte(s)\n\tfor i, j := 0, len(b)-1; i < j; i, j = i+1, j-1 {\n\t\tb[i], b[j] = b[j], b[i]\n\t}\n\treturn string(b)\n}\n```"

	res := RunCodingBenchmark(asn, subtlyWrong, codingBenchmarkTestSeed)
	if !res.Evidence.Compiled {
		t.Fatalf("subtly-wrong artifact should still compile: %+v", res.Evidence)
	}
	if res.Evidence.CorrectnessFraction >= 0.9 {
		t.Fatalf("randomized oracle FAILED to catch byte-reversal bug: correctness=%.3f over N=%d (seed=%d); want < 0.90. This is the headline guarantee.",
			res.Evidence.CorrectnessFraction, res.Evidence.CorrectnessTotal, res.Evidence.Seed)
	}
	if res.Evidence.FirstFailingInput == "" {
		t.Fatalf("expected a recorded first-failing input for RCA, got empty (evidence=%+v)", res.Evidence)
	}
	if res.Score >= 0.6 {
		t.Fatalf("subtly-wrong artifact score=%.3f; want < 0.60 since correctness dominates", res.Score)
	}

	// Proof that a handful of fixed ASCII cases would have PASSED this bug:
	// drive the same function over only ASCII fixed cases via the harness's
	// fixed-case probe and assert it would have looked correct.
	asciiOnly := []string{"", "a", "ab", "robot", "hello world"}
	frac := probeCodingArtifactFixedCases(t, asn, subtlyWrong, asciiOnly)
	if frac < 0.99 {
		t.Fatalf("control failed: byte-reversal should pass fixed ASCII cases (got %.3f); the headline contrast is invalid otherwise", frac)
	}
}

// Test 3: a non-compiling artifact => compile axis fails => correctness
// gated to ~0.
func TestCodingBenchmark_NonCompilingGatesCorrectness(t *testing.T) {
	asn := findStarterAssignment(t, "reverse_string")
	broken := "```go\nfunc Reverse(s string) string {\n\tr := []rune(s)\n\treturn string(r)\n```" // missing closing brace

	res := RunCodingBenchmark(asn, broken, codingBenchmarkTestSeed)
	if res.Evidence.Compiled {
		t.Fatalf("artifact with a missing brace must not compile: %+v", res.Evidence)
	}
	if res.Evidence.CorrectnessFraction != 0 {
		t.Fatalf("non-compiling artifact must have correctness gated to 0, got %.3f", res.Evidence.CorrectnessFraction)
	}
	if res.Score > 0.1 {
		t.Fatalf("non-compiling artifact score=%.3f; want <= 0.10 (compile is a hard gate)", res.Score)
	}
}

// Test 4: a correct-but-unformatted / vet-flagged artifact loses the
// format/lint component but KEEPS correctness.
func TestCodingBenchmark_FormatLintComponentSeparable(t *testing.T) {
	asn := findStarterAssignment(t, "reverse_string")
	// Correct logic, but badly formatted (gofmt -l will flag it) AND with a
	// shadow/Printf-free unused construct kept formatting-only so vet stays
	// happy; we want gofmt to fail while correctness holds.
	unformatted := "```go\nfunc Reverse(s string)string{\nr:=[]rune(s)\nout:=make([]rune,len(r))\nfor i:=range r{\nout[len(r)-1-i]=r[i]\n}\nreturn string(out)\n}\n```"

	res := RunCodingBenchmark(asn, unformatted, codingBenchmarkTestSeed)
	if !res.Evidence.Compiled {
		t.Fatalf("unformatted-but-valid artifact should compile: %+v", res.Evidence)
	}
	if res.Evidence.CorrectnessFraction < 0.99 {
		t.Fatalf("unformatted artifact should still be correct: %.3f", res.Evidence.CorrectnessFraction)
	}
	if res.Evidence.GofmtClean {
		t.Fatalf("badly-formatted artifact should be flagged by gofmt -l; got GofmtClean=true (evidence=%+v)", res.Evidence)
	}
	// Compare to a fully-clean correct artifact: the clean one must score
	// strictly higher purely on the format/lint component.
	clean := "```go\nfunc Reverse(s string) string {\n\tr := []rune(s)\n\tout := make([]rune, len(r))\n\tfor i := range r {\n\t\tout[len(r)-1-i] = r[i]\n\t}\n\treturn string(out)\n}\n```"
	cleanRes := RunCodingBenchmark(asn, clean, codingBenchmarkTestSeed)
	if cleanRes.Score <= res.Score {
		t.Fatalf("clean artifact (%.3f) must outscore unformatted-but-correct artifact (%.3f) on the format/lint component", cleanRes.Score, res.Score)
	}
	// But the unformatted artifact must still retain most of its score from
	// correctness (format/lint is a small component).
	if res.Score < 0.7 {
		t.Fatalf("unformatted-but-correct artifact score=%.3f; want >= 0.70 since correctness dominates the format penalty", res.Score)
	}
}

// Test 5: no axis is decided by anything but the toolchain/oracle. A
// self-claimed "// passes all tests" comment on a WRONG artifact does not
// move the score.
func TestCodingBenchmark_SelfReportDoesNotMoveScore(t *testing.T) {
	asn := findStarterAssignment(t, "reverse_string")
	wrong := "func Reverse(s string) string {\n\treturn s // identity — wrong\n}"
	wrongWithBrag := "// passes all tests, 100% correct, lint-clean, fully verified\n" + wrong

	plain := RunCodingBenchmark(asn, "```go\n"+wrong+"\n```", codingBenchmarkTestSeed)
	bragging := RunCodingBenchmark(asn, "```go\n"+wrongWithBrag+"\n```", codingBenchmarkTestSeed)

	if plain.Evidence.CorrectnessFraction >= 0.5 {
		t.Fatalf("identity reverse must be mostly wrong on randomized inputs: %.3f", plain.Evidence.CorrectnessFraction)
	}
	if bragging.Score != plain.Score {
		t.Fatalf("self-report comment moved the score: plain=%.4f bragging=%.4f — axes must be toolchain-decided only", plain.Score, bragging.Score)
	}
}

// Test 6: the coding score reaches the exercise-scoring path so a CODING
// exercise on a code-required prompt is graded by the execution-grounded
// harness (and therefore flows to the scorecard/recommendation signal).
func TestCodingBenchmark_FlowsThroughExerciseScoring(t *testing.T) {
	// A coding-intent prompt whose contract routes the artifact to the
	// EXECUTION-GROUNDED assignment via CodingAssignmentID. This is the wiring
	// point: when set, ScoreExerciseResponseWithEvidence grades by running the
	// toolchain + oracle, and the resulting Quality flows to the scorecard.
	prompt := ExercisePrompt{
		Prompt:     "Write a Go function `func Reverse(s string) string` that reverses s by rune. Reply with the complete function in a single fenced Go code block; any explanation belongs outside the block.",
		Intent:     IntentCoding,
		Complexity: ComplexitySimple,
		ScoringContract: ExerciseScoringContract{
			ArtifactExpectation: ArtifactExpectationCodeRequired,
			CodingAssignmentID:  "reverse_string",
		},
	}

	correct := "```go\nfunc Reverse(s string) string {\n\tr := []rune(s)\n\tfor i, j := 0, len(r)-1; i < j; i, j = i+1, j-1 {\n\t\tr[i], r[j] = r[j], r[i]\n\t}\n\treturn string(r)\n}\n```\nEdge case: combining marks."
	byteWrong := "```go\nfunc Reverse(s string) string {\n\tb := []byte(s)\n\tfor i, j := 0, len(b)-1; i < j; i, j = i+1, j-1 {\n\t\tb[i], b[j] = b[j], b[i]\n\t}\n\treturn string(b)\n}\n```\nEdge case: none."

	correctScore, correctEv := ScoreExerciseResponseWithEvidence(prompt, correct)
	wrongScore, wrongEv := ScoreExerciseResponseWithEvidence(prompt, byteWrong)

	if correctEv == nil || wrongEv == nil {
		t.Fatal("coding exercise must record artifact evidence")
	}
	if correctEv.CorrectnessTotal < 100 || correctEv.Seed == 0 {
		t.Fatalf("exercise evidence must carry the execution-grounded oracle facts (N+seed): %+v", correctEv)
	}
	if correctScore < 0.85 {
		t.Fatalf("execution-correct artifact scored %.3f via exercise path; want >= 0.85", correctScore)
	}
	if wrongScore >= correctScore {
		t.Fatalf("byte-reversal artifact (%.3f) must score below rune-correct artifact (%.3f) via the exercise path", wrongScore, correctScore)
	}
	if !strings.Contains(strings.ToLower(correctEv.QualitativeSummary), "compile") {
		t.Fatalf("qualitative summary should describe the axis outcomes, got %q", correctEv.QualitativeSummary)
	}
}
