package modelbench

import (
	"testing"

	"roboticus/internal/db"
	"roboticus/internal/llm"
)

// TestExecutionGroundedCodingScoreReachesRecommendation proves the
// execution-grounded coding benchmark score (run-the-toolchain, not
// LLM-judge) propagates into the operator-facing coding-capability signal:
// a model whose CODING artifacts are execution-correct outranks a model
// whose CODING artifacts are byte-reversal-wrong, in the UseCaseCoding
// recommendation — using each model's REAL harness score as its CODING
// AvgQuality.
func TestExecutionGroundedCodingScoreReachesRecommendation(t *testing.T) {
	asn := findReverseAssignment(t)
	const seed int64 = 0xC0DEF00D

	correct := "```go\nfunc Reverse(s string) string {\n\tr := []rune(s)\n\tout := make([]rune, len(r))\n\tfor i := range r {\n\t\tout[len(r)-1-i] = r[i]\n\t}\n\treturn string(out)\n}\n```"
	byteWrong := "```go\nfunc Reverse(s string) string {\n\tb := []byte(s)\n\tfor i, j := 0, len(b)-1; i < j; i, j = i+1, j-1 {\n\t\tb[i], b[j] = b[j], b[i]\n\t}\n\treturn string(b)\n}\n```"

	goodScore := llm.RunCodingBenchmark(asn, correct, seed).Score
	badScore := llm.RunCodingBenchmark(asn, byteWrong, seed).Score
	if goodScore <= badScore {
		t.Fatalf("harness must rank execution-correct (%.3f) above subtly-wrong (%.3f)", goodScore, badScore)
	}

	// Feed each model's REAL harness CODING score as its CODING AvgQuality;
	// hold other intents equal so the difference comes only from coding skill.
	entries := []db.ExerciseScorecardEntry{
		entry("ollama/good", llm.IntentCoding, goodScore, 1000, 3),
		entry("ollama/good", llm.IntentToolUse, 0.8, 1000, 3),
		entry("ollama/good", llm.IntentExecution, 0.8, 1000, 3),
		entry("ollama/bad", llm.IntentCoding, badScore, 1000, 3),
		entry("ollama/bad", llm.IntentToolUse, 0.8, 1000, 3),
		entry("ollama/bad", llm.IntentExecution, 0.8, 1000, 3),
	}
	recs := RecommendModelsByUseCase(entries, testConfig())
	coding := findUseCase(t, recs, UseCaseCoding)
	if len(coding.Local) < 2 {
		t.Fatalf("expected both models ranked for coding, got %+v", coding.Local)
	}
	if coding.Local[0].Model != "ollama/good" {
		t.Fatalf("execution-correct model must top the coding recommendation; got order %v", modelOrder(coding.Local))
	}
	if coding.Local[0].WeightedQuality <= coding.Local[1].WeightedQuality {
		t.Fatalf("coding signal did not propagate: good WQ=%.3f bad WQ=%.3f",
			coding.Local[0].WeightedQuality, coding.Local[1].WeightedQuality)
	}
}

func findReverseAssignment(t *testing.T) llm.CodingAssignment {
	t.Helper()
	for _, a := range llm.CodingAssignments() {
		if a.ID == "reverse_string" {
			return a
		}
	}
	t.Fatal("reverse_string assignment not found")
	return llm.CodingAssignment{}
}

func modelOrder(recs []Recommendation) []string {
	out := make([]string, len(recs))
	for i, r := range recs {
		out[i] = r.Model
	}
	return out
}
