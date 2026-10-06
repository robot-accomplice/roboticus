package llm

import (
	"os"
	"testing"
)

// TestRunCodingBenchmark_MissingImport_StillGrades drives the COMPLETE grader on
// the exact recorded deepseek-v4-flash CODING response (evaluator
// execution_grounded:rle_decode) that scored 0.05 with "artifact does NOT
// compile (compile gate failed)". The RLDecode algorithm is CORRECT, but the
// inline snippet uses strings.Builder without an `import "strings"` -- as chat
// snippets conventionally do -- and the oracle harness wrapped it in a fixed
// import list, so a correct answer failed the compile gate. The harness now
// resolves std-lib imports (goimports) before compiling, measuring the model's
// algorithm rather than its snippet-formatting. Offline, deterministic, no credits.
func TestRunCodingBenchmark_MissingImport_StillGrades(t *testing.T) {
	raw, err := os.ReadFile("testdata/coding_missing_import_response.txt")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	asn, ok := LookupCodingAssignment("rle_decode")
	if !ok {
		t.Fatal("rle_decode assignment not found")
	}
	res := RunCodingBenchmark(asn, string(raw), 4917226314972004706)
	t.Logf("score=%.2f found=%v compiled=%v correctness=%.0f%% summary=%q",
		res.Score, res.Evidence.ArtifactFound, res.Evidence.Compiled,
		res.Evidence.CorrectnessFraction*100, res.Evidence.QualitativeSummary)
	if !res.Evidence.Compiled {
		t.Fatalf("correct RLDecode failed the compile gate (missing import not resolved): %q", res.Evidence.QualitativeSummary)
	}
	if res.Score < 0.9 {
		t.Fatalf("correct RLDecode scored %.2f, want >=0.9", res.Score)
	}
}
